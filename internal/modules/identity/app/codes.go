package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/metrics"
)

const (
	// triesPerCode is how many guesses a code allows, and codesPerHour how
	// many a number is sent for one purpose.
	triesPerCode = 5
	codesPerHour = 3
)

// texts queues texts, and counts the codes among them (notify/app.Texts).
type texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
	CodesSince(ctx context.Context, conn database.Conn, since time.Time) (int64, error)
}

// Codes are sent by SMS to prove whose phone it is. No company is known yet.
type Codes struct {
	db     db
	texts  texts
	secret []byte
	perDay int
	now    func() time.Time
	log    *slog.Logger
}

// CodesDeps are what Codes need.
type CodesDeps struct {
	DB    db
	Texts texts
	// Secret keys the codes kept.
	Secret []byte
	// PerDay is how many the whole platform texts in a day; 0 is no limit.
	// Codes go to any number someone types in, so without one a script could
	// run up the SMS bill.
	PerDay int
	Now    func() time.Time
	Log    *slog.Logger
}

// NewCodes makes Codes.
func NewCodes(d CodesDeps) *Codes {
	return &Codes{db: d.DB, texts: d.Texts, secret: d.Secret, perDay: d.PerDay, now: d.Now, log: d.Log}
}

// Send texts a new code to a number.
func (c *Codes) Send(ctx context.Context, n identity.NewCode) error {
	return c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		// Those asking for one number take turns, or several at once would
		// all find it below the limit.
		if err := q.LockVerificationSubject(ctx, string(n.Purpose)+"|"+n.Phone); err != nil {
			return fmt.Errorf("take a turn for a code: %w", err)
		}
		recent, err := q.CountVerificationCodesSince(ctx, store.CountVerificationCodesSinceParams{
			Phone: n.Phone, Purpose: string(n.Purpose), CreatedAt: c.now().Add(-time.Hour),
		})
		if err != nil {
			return fmt.Errorf("count a number's codes: %w", err)
		}
		if recent >= codesPerHour {
			return identity.ErrCodeTooMany
		}
		// Asked for a code that won't be sent too, so that the answer is the
		// same for every number.
		if err := c.withinBudget(ctx, tx); err != nil {
			return err
		}
		code := drawn(digits, codeDigits)
		_, err = q.CreateVerificationCode(ctx, store.CreateVerificationCodeParams{
			Phone: n.Phone, Purpose: string(n.Purpose), CodeHash: c.hash(n.Phone, n.Purpose, code),
			ExpiresAt: c.now().Add(identity.CodeTTL),
		})
		if err != nil {
			return fmt.Errorf("keep a code: %w", err)
		}
		if n.Words != nil {
			c.texts.Queue(ctx, tx, notify.Text{
				TenantID: n.TenantID, Phone: n.Phone, Body: n.Words(code), Purpose: notify.Code,
			})
		}
		return nil
	})
}

// withinBudget refuses a code once the platform has texted a day's worth of
// them. The share used is measured, for the monitoring's alert.
func (c *Codes) withinBudget(ctx context.Context, conn database.Conn) error {
	if c.perDay <= 0 {
		return nil
	}
	sent, err := c.texts.CodesSince(ctx, conn, c.now().Add(-24*time.Hour))
	if err != nil {
		return fmt.Errorf("count the day's codes: %w", err)
	}
	budget := int64(c.perDay)
	if sent >= budget {
		metrics.VerificationBudgetUsed.Set(1)
		c.log.ErrorContext(ctx, "daily budget of verification codes reached: codes refused",
			slog.Int64("sent", sent), slog.Int64("budget", budget))
		return identity.ErrCodesPaused
	}
	sent++ // with this one
	metrics.VerificationBudgetUsed.Set(float64(sent) / float64(budget))
	if sent*5 == budget*4 {
		c.log.WarnContext(ctx, "80% of the daily budget of verification codes used",
			slog.Int64("sent", sent), slog.Int64("budget", budget))
	}
	return nil
}

// Verify checks a code without using it up, and is its ID for Consume. The try
// counts whatever happens next, so it is made outside the caller's transaction.
func (c *Codes) Verify(
	ctx context.Context, phone string, purpose identity.CodePurpose, code string,
) (uuid.UUID, error) {
	q := store.New(c.db)
	kept, err := q.GetActiveVerificationCode(ctx, store.GetActiveVerificationCodeParams{
		Phone: phone, Purpose: string(purpose),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, identity.ErrCodeInvalid
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find a code: %w", err)
	}
	// Counted first, in one statement that keeps the limit too, so that
	// guesses sent together have no more tries between them.
	_, err = q.CountVerificationAttempt(ctx, store.CountVerificationAttemptParams{
		ID: kept.ID, MaxAttempts: triesPerCode,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, identity.ErrCodeAttempts
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("count a try at a code: %w", err)
	}
	if !hmac.Equal([]byte(kept.CodeHash), []byte(c.hash(phone, purpose, code))) {
		return uuid.Nil, identity.ErrCodeInvalid
	}
	return kept.ID, nil
}

// Consume uses up a code that Verify accepted, in the transaction of what it
// unlocks: it is spent only if that is saved too. One that another request
// used meanwhile is refused.
func (c *Codes) Consume(ctx context.Context, conn database.Conn, id uuid.UUID) error {
	n, err := store.New(conn).ConsumeVerificationCode(ctx, id)
	if err != nil {
		return fmt.Errorf("use up a code: %w", err)
	}
	if n == 0 {
		return identity.ErrCodeInvalid
	}
	return nil
}

// Check is Verify and Consume, for a code that unlocks nothing that is saved.
func (c *Codes) Check(ctx context.Context, phone string, purpose identity.CodePurpose, code string) error {
	id, err := c.Verify(ctx, phone, purpose, code)
	if err != nil {
		return err
	}
	return c.Consume(ctx, c.db, id)
}

// DeleteExpired removes codes a day after they expired.
func (c *Codes) DeleteExpired(ctx context.Context) error {
	return store.New(c.db).DeleteExpiredVerificationCodes(ctx)
}

// hash is how a code is kept: keyed with the secret, to its phone and purpose,
// since six digits alone are soon tried.
func (c *Codes) hash(phone string, purpose identity.CodePurpose, code string) string {
	m := hmac.New(sha256.New, c.secret)
	m.Write(fmt.Appendf(nil, "%s|%s|%s", purpose, phone, code))
	return hex.EncodeToString(m.Sum(nil))
}
