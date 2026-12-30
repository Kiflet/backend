package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// phoneLoads are the loads of a phone (shipments/app.Service).
type phoneLoads interface {
	// ForPhone are the latest loads with any company that were booked with a phone
	// or are received by it, newest first: at most 50, of the last 90 days.
	ForPhone(ctx context.Context, conn database.Conn, phone string) ([]shipments.PhoneShipment, error)
}

// codes are the codes texted to a phone (identity/app.Codes).
type codes interface {
	Send(ctx context.Context, n identity.NewCode) error
	Check(ctx context.Context, phone string, purpose identity.CodePurpose, code string) error
}

// Lookups list a phone's loads to whoever proves that they hold it.
type Lookups struct {
	db     database.Conn
	loads  phoneLoads
	codes  codes
	secret []byte
	app    string
	now    func() time.Time
}

// LookupsDeps are what Lookups needs of the rest of the app.
type LookupsDeps struct {
	DB    database.Conn
	Loads phoneLoads
	Codes codes
	// Secret is the deployment's, which passes are signed with.
	Secret []byte
	// AppName is what the text with the code calls us.
	AppName string
	Now     func() time.Time
}

// NewLookups makes Lookups.
func NewLookups(d LookupsDeps) *Lookups {
	return &Lookups{db: d.DB, loads: d.Loads, codes: d.Codes, secret: d.Secret, app: d.AppName, now: d.Now}
}

// AskCode texts a code, in lang, to a phone that has loads, and is the number as we
// keep it. The answer is the same for one that has none, and its code counts towards
// the hourly limit all the same, so that no one learns which numbers have loads.
func (l *Lookups) AskCode(ctx context.Context, written, lang string) (string, error) {
	number, err := phone.Normalize(written)
	if err != nil {
		return "", domain.ErrPhone
	}
	loads, err := l.loads.ForPhone(ctx, l.db, number)
	if err != nil {
		return "", err
	}
	code := identity.NewCode{Phone: number, Purpose: identity.CodeTracking}
	if len(loads) > 0 {
		code.Words = func(code string) string { return text.T(lang, "sms.lookup_code", l.app, code) }
	}
	return number, l.codes.Send(ctx, code)
}

// passLasts is how long someone who proved that they hold a phone may list its loads.
const passLasts = 30 * time.Minute

// Pass proves that whoever has its token holds a phone, until it ends.
type Pass struct {
	Token string
	Until time.Time
	// Lasts is how long that is from now.
	Lasts time.Duration
}

// Verify uses up the code texted to a phone, for a pass to its loads.
func (l *Lookups) Verify(ctx context.Context, written, code string) (Pass, error) {
	number, err := phone.Normalize(written)
	if err != nil {
		return Pass{}, domain.ErrPhone
	}
	if err := l.codes.Check(ctx, number, identity.CodeTracking, strings.TrimSpace(code)); err != nil {
		return Pass{}, err
	}
	until := l.now().Add(passLasts)
	ends := strconv.FormatInt(until.Unix(), 10)
	return Pass{Token: number + "." + ends + "." + l.sign(number, ends), Until: until, Lasts: passLasts}, nil
}

// Loads are the recent loads of the phone that a pass is for.
func (l *Lookups) Loads(ctx context.Context, token string) (number string, loads []shipments.PhoneShipment, err error) {
	number, ok := l.holder(token)
	if !ok {
		return "", nil, domain.ErrPassExpired
	}
	loads, err = l.loads.ForPhone(ctx, l.db, number)
	return number, loads, err
}

// holder is the phone that a pass is for; false for one that has ended, or isn't ours.
func (l *Lookups) holder(token string) (string, bool) {
	number, rest, _ := strings.Cut(token, ".")
	ends, signature, _ := strings.Cut(rest, ".")
	until, err := strconv.ParseInt(ends, 10, 64)
	if err != nil || l.now().Unix() > until {
		return "", false
	}
	return number, hmac.Equal([]byte(signature), []byte(l.sign(number, ends)))
}

func (l *Lookups) sign(number, ends string) string {
	mac := hmac.New(sha256.New, l.secret)
	mac.Write([]byte("lookup|" + number + "|" + ends))
	return hex.EncodeToString(mac.Sum(nil))
}
