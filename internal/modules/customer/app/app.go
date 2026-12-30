// Package app is the customer module's implementation.
package app

import (
	"context"
	"crypto/hmac"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/customer"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// Companies finds a company (tenancy/app.Companies).
type Companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// Loads finds loads for the people they are for, and keeps what they answer
// (shipments/app.Service).
type Loads interface {
	ByTrackingNumber(ctx context.Context, conn database.Conn, trackingNumber string) (shipments.Shipment, error)
	// ByConfirmToken finds the one a customer's confirmation link is for.
	ByConfirmToken(ctx context.Context, conn database.Conn, confirmToken *string) (shipments.Shipment, error)
	// ForPhone are a person's latest loads with any company, booked with their
	// phone or received by it, newest first: at most 50, of the last 90 days.
	ForPhone(ctx context.Context, conn database.Conn, phone string) ([]shipments.PhoneShipment, error)
	PublicEvents(ctx context.Context, conn database.Conn, shipmentID uuid.UUID) ([]shipments.PublicEvent, error)

	// GetForUpdate locks the load in conn's transaction.
	GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)
	SetCustomerConfirmation(
		ctx context.Context, conn database.Conn, arg shipments.CustomerConfirmation,
	) (shipments.Shipment, error)
	SetCustomerFeedback(
		ctx context.Context, conn database.Conn, arg shipments.CustomerFeedback,
	) (shipments.Shipment, error)
	Record(ctx context.Context, tx *database.Tx, a identity.Actor, sh shipments.Shipment, c shipments.Change) (bool, error)
}

// Deps are what the module needs of the rest. The functions are of parts
// not in modules yet (docs/migration.md, section 5): positions, proofs and
// the codes texted to a phone.
type Deps struct {
	Conn      database.Conn
	Shipments Loads
	Companies Companies
	AppName   string
	// Sign returns an HMAC of value under the deployment's secret.
	Sign func(value string) string
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	// InTx runs fn in a transaction, and its subscribers' work with it.
	InTx func(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
	// LastFix is where a load on the road was last seen; false when it
	// hasn't been.
	LastFix func(ctx context.Context, sh shipments.Shipment) (Fix, bool)
	// Proof is a load's proof of delivery, or nil.
	Proof func(ctx context.Context, sh shipments.Shipment) *customer.Proof
	// ProofFile opens a picture of the proof; one that isn't there is an
	// apperror NotFound.
	ProofFile func(ctx context.Context, sh shipments.Shipment, n int) (proof.Picture, error)
	// SendCode texts a code to a number, or, with a nil words, only counts
	// it towards the number's limit.
	SendCode func(ctx context.Context, phone string, words func(code string) string) error
	// CheckCode uses up a code texted to a number.
	CheckCode func(ctx context.Context, phone, code string) error
}

// Fix is a truck's position.
type Fix struct {
	Lat, Lng float64
	At       time.Time
}

// Service is customer.Customers.
type Service struct{ Deps }

var _ customer.Customers = (*Service)(nil)

// New is the customer module.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d}
}

// Track is customer.Customers.Track.
func (s *Service) Track(ctx context.Context, number, lang string) (*customer.Tracking, error) {
	sh, err := s.Shipments.ByTrackingNumber(ctx, s.Conn, strings.ToUpper(strings.TrimSpace(number)))
	if apperror.IsNotFound(err) {
		return nil, customer.ErrNumberUnknown
	}
	if err != nil {
		return nil, err
	}
	// Found, it is its company's: the rest is read as that company.
	ctx = database.ForCompany(ctx, sh.TenantID)
	company, err := s.Companies.Get(ctx, s.Conn, sh.TenantID)
	if err != nil {
		return nil, err
	}
	if !text.Valid(lang) {
		lang = company.CustomerLanguage
	}

	t := &customer.Tracking{
		TrackingNumber: sh.TrackingNumber,
		Status:         sh.Status,
		StatusLabel:    text.Status(lang, sh.Status),
		CompanyName:    company.Name,
		CompanyPhone:   company.ContactPhone,
		Origin:         shipments.Place(sh.OriginCity, sh.OriginAddress),
		Destination:    shipments.Place(sh.DestinationCity, sh.DestinationAddress),
		ETA:            sh.EstimatedDelivery,
		DeliveredAt:    sh.ActualDelivery,
		Confirmed:      sh.CustomerConfirmedAt != nil,
		ConfirmByText:  company.SMSOnDelivered,
		Steps:          steps(lang, sh.Status),
		Lang:           lang,
	}
	// The map shows towns, not the customer's gate.
	if o, ok := geo.Lookup(deref(sh.OriginCity)); ok {
		t.OriginLat, t.OriginLng = o.Lat, o.Lng
	}
	if d, ok := geo.Lookup(deref(sh.DestinationCity)); ok {
		t.DestLat, t.DestLng = d.Lat, d.Lng
	}
	if t.ETA != nil && !shipments.IsFinal(sh.Status) && s.Now().After(*t.ETA) {
		t.Late = true
	}
	if shipments.IsOnRoad(sh.Status) {
		if fix, ok := s.LastFix(ctx, sh); ok {
			t.LastSeen = roughly(lang, fix)
			if t.DestLat != 0 {
				t.KmLeft = int(math.Round(geo.RoadKM(fix.Lat, fix.Lng, t.DestLat, t.DestLng)))
			}
		}
	}

	history, err := s.Shipments.PublicEvents(ctx, s.Conn, sh.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range history {
		if u, ok := update(lang, company.Name, e); ok {
			t.Updates = append(t.Updates, u)
			reach(t.Steps, u)
		}
	}
	return t, nil
}

// roughly is a position rounded to about 5 km, with the nearest town.
func roughly(lang string, f Fix) *customer.Position {
	p := &customer.Position{Lat: math.Round(f.Lat*20) / 20, Lng: math.Round(f.Lng*20) / 20, At: f.At}
	near, d := geo.Nearest(f.Lat, f.Lng)
	switch {
	case d < 10000:
		p.Near = text.T(lang, "place.near", near.Name)
	case d < 80000:
		p.Near = text.T(lang, "place.km_from", int(math.Round(d/1000)), near.Name)
	default:
		p.Near = text.T(lang, "place.on_road")
	}
	return p
}

var (
	stepCodes = []string{customer.StepBooked, customer.StepPreparing, customer.StepOnTheWay, customer.StepArrived, customer.StepDelivered}
	// stepAt is the stage each status is; a cancelled load is at none.
	stepAt = map[string]int{
		shipments.StatusPending: 0, shipments.StatusAssigned: 1,
		shipments.StatusInTransit: 2, shipments.StatusDelayed: 2, shipments.StatusIssue: 2,
		shipments.StatusArrived: 3, shipments.StatusDelivered: 4,
	}
)

func steps(lang, status string) []customer.Step {
	at, ok := stepAt[status]
	if !ok {
		at = -1
	}
	out := make([]customer.Step, len(stepCodes))
	for i, c := range stepCodes {
		out[i] = customer.Step{Code: c, Label: text.T(lang, "step."+c), Done: i <= at, Current: i == at}
	}
	return out
}

// reach dates the stage an update began: the first time, of a load that
// has moved back and forth. A delay is not the start of the journey.
func reach(steps []customer.Step, u customer.Update) {
	at := -1
	switch u.Code {
	case updateBooked:
		at = 0
	case updateAssigned:
		at = 1
	case shipments.StatusInTransit, shipments.StatusArrived, shipments.StatusDelivered:
		at = stepAt[u.Code]
	}
	if at >= 0 && steps[at].Done && steps[at].At == nil {
		steps[at].At = &u.At
	}
}

// What an update is when it isn't a move to a status.
const (
	updateBooked    = "booked"
	updateAssigned  = "assigned"
	updateConfirmed = "confirmed"
)

// update is an entry of a load's public history in the customer's words;
// false for one they aren't told of.
func update(lang, company string, e shipments.PublicEvent) (customer.Update, bool) {
	u := customer.Update{At: e.OccurredAt}
	switch e.EventType {
	case "created":
		u.Code, u.Label = updateBooked, text.T(lang, "event.booked")
	case "assigned":
		u.Code, u.Label = updateAssigned, text.T(lang, "event.assigned")
	case "customer_confirmed":
		u.Code, u.Label = updateConfirmed, text.T(lang, "event.confirmed")
	case "status_changed", "status_updated":
		u.Code = deref(e.ToStatus)
		u.Label = text.Status(lang, u.Code)
		var about []string
		switch {
		case u.Code == shipments.StatusDelayed && e.Reason != nil:
			about = append(about, text.Reason(lang, *e.Reason))
		case u.Code == shipments.StatusCancelled:
			about = append(about, text.T(lang, "event.contact", company))
		}
		// Where a load was delivered is the customer's own address.
		if e.Latitude != nil && e.Longitude != nil && u.Code != shipments.StatusDelivered {
			if near, d := geo.Nearest(*e.Latitude, *e.Longitude); d < 50000 {
				about = append(about, text.T(lang, "place.near", near.Name))
			}
		}
		u.Detail = strings.Join(about, " · ")
	default:
		return u, false
	}
	return u, true
}

// RequestCode is customer.Customers.RequestCode.
func (s *Service) RequestCode(ctx context.Context, raw, lang string) (string, error) {
	p, err := phone.Normalize(raw)
	if err != nil {
		return "", customer.ErrPhone
	}
	loads, err := s.Shipments.ForPhone(ctx, s.Conn, p)
	if err != nil {
		return "", err
	}
	// A number without loads gets no text, but its code is counted all the
	// same, so it reaches the hourly limit like any other number and the
	// form tells no one which numbers have loads.
	var words func(string) string
	if len(loads) > 0 {
		words = func(code string) string { return text.T(lang, "sms.lookup_code", s.AppName, code) }
	}
	return p, s.SendCode(ctx, p, words)
}

// VerifyCode is customer.Customers.VerifyCode. The token is the number,
// when it expires and their signature.
func (s *Service) VerifyCode(ctx context.Context, raw, code string) (string, error) {
	p, err := phone.Normalize(raw)
	if err != nil {
		return "", customer.ErrPhone
	}
	if err := s.CheckCode(ctx, p, strings.TrimSpace(code)); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(s.Now().Add(customer.LookupTTL).Unix(), 10)
	return p + "." + exp + "." + s.signature(p, exp), nil
}

func (s *Service) signature(phone, exp string) string { return s.Sign("lookup|" + phone + "|" + exp) }

// Phone is customer.Customers.Phone.
func (s *Service) Phone(token string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || s.Now().Unix() > exp {
		return "", false
	}
	if !hmac.Equal([]byte(s.signature(parts[0], parts[1])), []byte(parts[2])) {
		return "", false
	}
	return parts[0], true
}

// Loads is customer.Customers.Loads.
func (s *Service) Loads(ctx context.Context, phone string) ([]customer.Load, error) {
	rows, err := s.Shipments.ForPhone(ctx, s.Conn, phone)
	if err != nil {
		return nil, err
	}
	out := make([]customer.Load, len(rows))
	for i, r := range rows {
		out[i] = customer.Load{
			TrackingNumber: r.TrackingNumber, Status: r.Status, CompanyName: r.CompanyName,
			Origin: deref(r.OriginCity), Destination: deref(r.DestinationCity),
			ETA: r.EstimatedDelivery, DeliveredAt: r.ActualDelivery, BookedAt: r.CreatedAt,
		}
	}
	return out, nil
}

// byLink finds the load a confirmation link is for, while the link works.
func (s *Service) byLink(ctx context.Context, token string) (shipments.Shipment, error) {
	if len(token) < 20 {
		return shipments.Shipment{}, customer.ErrLinkGone
	}
	sh, err := s.Shipments.ByConfirmToken(ctx, s.Conn, &token)
	if apperror.IsNotFound(err) {
		return sh, customer.ErrLinkGone
	}
	if err == nil && sh.ActualDelivery != nil && s.Now().Sub(*sh.ActualDelivery) > customer.LinkTTL {
		return sh, customer.ErrLinkGone
	}
	return sh, err
}

// Delivery is customer.Customers.Delivery.
func (s *Service) Delivery(ctx context.Context, token string) (*customer.Delivery, error) {
	sh, err := s.byLink(ctx, token)
	if err != nil {
		return nil, err
	}
	ctx = database.ForCompany(ctx, sh.TenantID)
	company, err := s.Companies.Get(ctx, s.Conn, sh.TenantID)
	if err != nil {
		return nil, err
	}
	return &customer.Delivery{
		TrackingNumber: sh.TrackingNumber, Status: sh.Status,
		CompanyName: company.Name, CompanyPhone: company.ContactPhone, Lang: company.CustomerLanguage,
		Origin: deref(sh.OriginCity), Destination: deref(sh.DestinationCity), Cargo: deref(sh.CargoDescription),
		DeliveredAt: sh.ActualDelivery, Proof: s.Proof(ctx, sh),
		ConfirmedAt: sh.CustomerConfirmedAt, Problem: deref(sh.CustomerFeedback),
	}, nil
}

// Answer is customer.Customers.Answer. The shipment is locked, so that a
// link opened on two phones, or tapped twice, records one answer.
func (s *Service) Answer(ctx context.Context, token string, received bool, note string) error {
	found, err := s.byLink(ctx, token)
	if err != nil {
		return err
	}
	note = cut(strings.TrimSpace(note), customer.MaxNote)
	if !received && note == "" {
		return customer.ErrNoteRequired
	}
	ctx = database.ForCompany(ctx, found.TenantID)
	return s.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		sh, err := s.Shipments.GetForUpdate(ctx, tx, found.TenantID, found.ID)
		if err != nil {
			return err
		}
		if sh.Status != shipments.StatusDelivered {
			return customer.ErrLinkGone
		}
		if received && sh.CustomerConfirmedAt != nil || !received && deref(sh.CustomerFeedback) == note {
			return nil
		}
		change := shipments.Change{Note: note, OccurredAt: s.Now()}
		if received {
			change.Type, change.Public = "customer_confirmed", true
			var kept *string
			if note != "" {
				kept = &note
			}
			sh, err = s.Shipments.SetCustomerConfirmation(ctx, tx, shipments.CustomerConfirmation{ID: sh.ID, TenantID: sh.TenantID, Feedback: kept})
		} else {
			change.Type = "customer_issue"
			sh, err = s.Shipments.SetCustomerFeedback(ctx, tx, shipments.CustomerFeedback{ID: sh.ID, TenantID: sh.TenantID, Feedback: &note})
		}
		if err != nil {
			return err
		}
		if change.Company, err = s.Companies.Get(ctx, tx, sh.TenantID); err != nil {
			return err
		}
		name, _ := shipments.Receiver(sh)
		_, err = s.Shipments.Record(ctx, tx, identity.Actor{TenantID: sh.TenantID, Name: name, Source: identity.SourceCustomer}, sh, change)
		return err
	})
}

// ProofFile is customer.Customers.ProofFile.
func (s *Service) ProofFile(ctx context.Context, token string, n int) (proof.Picture, error) {
	sh, err := s.byLink(ctx, token)
	if err != nil {
		return proof.Picture{}, err
	}
	picture, err := s.Deps.ProofFile(database.ForCompany(ctx, sh.TenantID), sh, n)
	if apperror.IsNotFound(err) {
		return proof.Picture{}, customer.ErrNoFile
	}
	return picture, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// cut keeps the first n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
