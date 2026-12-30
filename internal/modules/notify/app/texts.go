package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/sms"
)

// textProvider carries texts to phones (sms.SMSProvider).
type textProvider interface {
	Name() string
	// Send tries once, and returns the provider's name for the text, which its
	// delivery reports give.
	Send(ctx context.Context, to, body string, kind sms.MessageType) (string, error)
}

// allowances say how many texts a company may send, which is its plan's to
// say.
type allowances interface {
	TextAllowance(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (notify.Allowance, error)
}

// Texts are the texts Kiflet sends. They are written with the change they are
// about and sent once it has committed, tried again when the provider can't
// take them.
type Texts struct {
	db         *database.Pool
	q          *store.Queries
	provider   textProvider
	work       *work.Handoff
	allowances allowances
	paused     func(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, why string) error
	now        func() time.Time
	log        *slog.Logger
}

// TextsDeps are what Texts needs.
type TextsDeps struct {
	DB         *database.Pool
	Provider   textProvider
	Work       *work.Handoff
	Allowances allowances
	Now        func() time.Time
	Log        *slog.Logger
}

// NewTexts makes Texts.
func NewTexts(d TextsDeps) *Texts {
	return &Texts{
		db: d.DB, q: store.New(d.DB), provider: d.Provider, work: d.Work, allowances: d.Allowances,
		paused: func(context.Context, *database.Tx, uuid.UUID, string) error { return nil }, now: d.Now, log: d.Log,
	}
}

// WhenPaused has tell called, in the transaction of the text, each time a
// company has sent all the texts it may, with what to tell its office. It is
// set as the app is put together: the alerts it raises are texted, so they are
// made after Texts.
func (t *Texts) WhenPaused(
	tell func(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, why string) error,
) {
	t.paused = tell
}

// Queue has a text sent once tx has committed. One that can't be sent, or
// would take its company over its limits, is kept in its log as skipped, with
// the reason. What goes wrong here is logged and not returned: the change
// matters more than the text about it.
func (t *Texts) Queue(ctx context.Context, tx *database.Tx, m notify.Text) {
	if err := t.queue(ctx, tx, m); err != nil {
		t.log.ErrorContext(ctx, "queue a text", logger.Err(err), slog.String("purpose", string(m.Purpose)))
	}
}

func (t *Texts) queue(ctx context.Context, tx *database.Tx, m notify.Text) error {
	number, err := phone.Normalize(m.Phone)
	if err != nil {
		return t.skip(ctx, tx, m, "invalid phone number")
	}
	m.Phone = number
	parts := domain.Parts(m.Body)
	refusal, err := t.refusal(ctx, tx, m.TenantID, parts)
	if err != nil {
		return fmt.Errorf("check the company's limits: %w", err)
	}
	if refusal != nil {
		if err := t.paused(ctx, tx, m.TenantID, refusal.Alert); err != nil {
			return fmt.Errorf("tell the office that its texts are paused: %w", err)
		}
		return t.skip(ctx, tx, m, refusal.Reason)
	}
	id, err := store.New(tx).QueueText(ctx, store.QueueTextParams{
		TenantID: database.OrNull(m.TenantID), ShipmentID: database.OrNull(m.ShipmentID), Phone: m.Phone, Body: m.Body,
		Purpose: string(m.Purpose), Sensitive: m.Purpose.Secret(), Segments: parts,
	})
	if err != nil {
		return err
	}
	kind := work.Texts
	if m.Purpose.Secret() {
		kind = work.Codes
	}
	tx.AfterCommit(func() { t.work.Give(ctx, kind, []uuid.UUID{id}) })
	return nil
}

// skip keeps a text that won't be sent, for the company's log.
func (t *Texts) skip(ctx context.Context, conn database.Conn, m notify.Text, why string) error {
	return store.New(conn).RecordUnsentText(ctx, store.RecordUnsentTextParams{
		TenantID: database.OrNull(m.TenantID), ShipmentID: database.OrNull(m.ShipmentID), Phone: m.Phone,
		Body: kept(m.Purpose.Secret(), m.Body), Purpose: string(m.Purpose), LastError: &why,
	})
}

// refusal says why a company may not send a text of so many parts; nil when it
// may, or when no company sends it. Nothing is locked for the count, so a burst
// may pass a limit by a few, which is harmless.
func (t *Texts) refusal(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, parts int32,
) (*domain.Refusal, error) {
	if tenantID == uuid.Nil {
		return nil, nil //nolint:nilnil // no company, no limits
	}
	given, err := t.allowances.TextAllowance(ctx, conn, tenantID)
	if err != nil {
		return nil, err
	}
	allowed := domain.Allowance(given)
	q := store.New(conn)
	sentSince := func(since time.Time) (int64, error) {
		return q.CountPartsSince(ctx, store.CountPartsSinceParams{TenantID: &tenantID, Since: since})
	}
	lastHour, err := sentSince(t.now().Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	if no := allowed.Hour(lastHour, parts); no != nil || !allowed.OnTrial() {
		return no, nil
	}
	sent, err := sentSince(allowed.TrialSince)
	if err != nil {
		return nil, err
	}
	return allowed.WholeTrial(sent, parts), nil
}
