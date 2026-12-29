package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/pkg/logger"
)

const (
	// repliesPerHour is how many answers one number gets in an hour. A phone
	// that answers every text by itself, or a network's own messages, would
	// otherwise trade texts with Kiflet without end.
	repliesPerHour = 10
	// receivedLength is how much of a received text is kept.
	receivedLength = 480
)

// people finds whose number a text came from (identity/app.Users).
type people interface {
	ByPhone(ctx context.Context, conn database.Conn, phone string) (identity.User, error)
}

// driverLoads are the loads a driver has on hand (shipments.Shipments).
type driverLoads interface {
	ActiveForDriver(ctx context.Context, conn database.Conn, d shipments.DriverShipments) ([]shipments.Shipment, error)
}

// moves move a load on, as its driver texted (shipments/app.Moves).
type moves interface {
	// Change returns shipments.ErrSameStatus when the load has moved already.
	Change(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
	) (shipments.Shipment, error)
}

// Inbox reads the texts sent to Kiflet's number, most of them from drivers
// without data who report on a load. Only drivers are answered, so that a
// stranger can't have Kiflet spend money, and only so many times an hour.
type Inbox struct {
	db     *database.Pool
	q      *store.Queries
	texts  *Texts
	people people
	loads  driverLoads
	moves  moves
	now    func() time.Time
	log    *slog.Logger
}

// InboxDeps are what an Inbox needs.
type InboxDeps struct {
	DB     *database.Pool
	Texts  *Texts
	People people
	Loads  driverLoads
	Moves  moves
	Now    func() time.Time
	Log    *slog.Logger
}

// NewInbox makes an Inbox.
func NewInbox(d InboxDeps) *Inbox {
	return &Inbox{
		db: d.DB, q: store.New(d.DB), texts: d.Texts, people: d.People, loads: d.Loads, moves: d.Moves, now: d.Now,
		log: d.Log,
	}
}

// Receive does what a text asks, and says what that was.
func (b *Inbox) Receive(ctx context.Context, in notify.ReceivedText) (notify.Handled, error) {
	// The number says whose driver it is, if anyone's.
	ctx = database.ForEveryCompany(ctx)
	from, err := phone.Normalize(in.From)
	if err != nil { // no number that could be answered
		detail := fmt.Sprintf("%q is not a phone number we can read.", in.From)
		return notify.Handled{Outcome: "bad_number", Detail: detail}, nil //nolint:nilerr // that is the outcome
	}
	// Recorded first: a text the provider sends again is known by its name for
	// it, and goes no further.
	id, err := b.record(ctx, from, in)
	if errors.Is(err, pgx.ErrNoRows) {
		return notify.Handled{
			Outcome: "duplicate", Detail: "This message was received before, so it was not handled again.",
		}, nil
	}
	if err != nil {
		return notify.Handled{}, err
	}
	said, readable := domain.ParseDriverText(in.Body)
	switch said.Keyword {
	case domain.Stop:
		return notify.Handled{
			Outcome: "opted_out", Detail: from + " gets no more text messages until it sends START.",
		}, b.q.OptOut(ctx, from)
	case domain.Start:
		return notify.Handled{Outcome: "opted_in", Detail: from + " gets text messages again."}, b.q.OptIn(ctx, from)
	case domain.Help:
		readable = false // answered with the codes, as what can't be read is
	}

	driver, known, err := b.driverOf(ctx, from)
	if err != nil {
		return notify.Handled{}, err
	}
	if !known {
		return notify.Handled{
			Outcome: "unknown_sender",
			Detail:  from + " is not an active driver's number, so the message was logged and not answered.",
		}, nil
	}
	b.file(ctx, id, driver.TenantID, uuid.Nil)
	c := conversation{Inbox: b, driver: driver, phone: from, textID: id}
	ctx = database.ForCompany(ctx, driver.TenantID)
	if !readable {
		return c.answer(ctx, uuid.Nil, notify.Handled{
			Outcome: "replied", Reply: domain.HelpText,
			Detail: "Not a status report, so " + driver.FullName + " was sent the list of codes.",
		})
	}
	return c.report(ctx, said)
}

// driverOf finds the driver whose number a text came from. It says false when it
// is no one's, someone else's or a former driver's.
func (b *Inbox) driverOf(ctx context.Context, number string) (identity.User, bool, error) {
	u, err := b.people.ByPhone(ctx, b.db, number)
	if errors.Is(err, identity.ErrNoUser) {
		return identity.User{}, false, nil
	}
	return u, identity.IsDriver(u) && u.IsActive, err
}

func (b *Inbox) record(ctx context.Context, from string, in notify.ReceivedText) (uuid.UUID, error) {
	provider := b.texts.provider.Name()
	return b.q.RecordReceivedText(ctx, store.RecordReceivedTextParams{
		Phone: from, Body: domain.Cut(in.Body, receivedLength), Provider: &provider,
		ProviderMessageID: database.OrNull(strings.TrimSpace(in.MessageID)),
	})
}

// file puts a received text in a company's log, and with a load. Until now it
// was no company's.
func (b *Inbox) file(ctx context.Context, id, tenantID, shipmentID uuid.UUID) {
	err := b.q.FileReceivedText(database.ForEveryCompany(ctx), store.FileReceivedTextParams{
		ID: id, TenantID: &tenantID, ShipmentID: database.OrNull(shipmentID),
	})
	if err != nil {
		b.log.ErrorContext(ctx, "file a received text", logger.Err(err))
	}
}

// conversation is a text from a driver, being dealt with.
type conversation struct {
	*Inbox
	driver identity.User
	phone  string
	textID uuid.UUID
}

// report records what the driver says of one of their loads, and answers.
func (c conversation) report(ctx context.Context, said domain.DriverText) (notify.Handled, error) {
	active, err := c.loads.ActiveForDriver(ctx, c.db, shipments.DriverShipments{
		DriverID: &c.driver.ID, TenantID: c.driver.TenantID,
	})
	if err != nil {
		return notify.Handled{}, err
	}
	numbers := make([]string, len(active))
	for i, s := range active {
		numbers[i] = s.TrackingNumber
	}
	i, why := domain.Match(numbers, said.Ref)
	if i < 0 {
		return c.answer(ctx, uuid.Nil, notify.Handled{
			Outcome: "replied", Detail: "No shipment matched, so " + c.driver.FullName + " was told why.", Reply: why,
		})
	}
	load := active[i]
	c.file(ctx, c.textID, c.driver.TenantID, load.ID)
	_, err = c.moves.Change(ctx, identity.Actor{
		UserID: c.driver.ID, TenantID: c.driver.TenantID, Name: c.driver.FullName, Role: c.driver.Role,
		Source: identity.SourceSMS,
	}, load.ID, nil, shipments.StatusChange{Status: said.Status, Note: said.Note})
	outcome, ok := outcomeOf(err, load.TrackingNumber, said.Status)
	if !ok {
		return notify.Handled{}, err
	}
	return c.answer(ctx, load.ID, outcome)
}

// outcomeOf words what became of a report on a load. It says false of an error
// that isn't the driver's to know.
func outcomeOf(err error, tracking, status string) (notify.Handled, bool) {
	ref, label := shipments.ShortRef(tracking), text.Label(text.English, text.Office, text.KindStatus, status)
	if err == nil {
		return notify.Handled{
			Outcome: "recorded", Detail: fmt.Sprintf("%s recorded on %s.", label, tracking),
			Reply: fmt.Sprintf("%s: %s recorded. Thank you.", ref, label),
		}, true
	}
	if errors.Is(err, shipments.ErrSameStatus) {
		return notify.Handled{
			Outcome: "unchanged", Detail: fmt.Sprintf("%s was already %s.", tracking, strings.ToLower(label)),
			Reply: fmt.Sprintf("%s is already %s.", ref, label),
		}, true
	}
	refused, ok := apperror.As(err)
	if !ok {
		return notify.Handled{}, false
	}
	return notify.Handled{
		Outcome: "refused", Detail: fmt.Sprintf("Not applied to %s: %s", tracking, refused.Message),
		Reply: fmt.Sprintf("%s: %s", ref, refused.Message),
	}, true
}

// answer texts the driver h's reply, unless they have had enough of them for
// an hour.
func (c conversation) answer(ctx context.Context, shipmentID uuid.UUID, h notify.Handled) (notify.Handled, error) {
	had, err := c.q.CountRepliesSince(ctx, store.CountRepliesSinceParams{
		Phone: c.phone, Since: c.now().Add(-time.Hour),
	})
	if err != nil {
		return notify.Handled{}, err
	}
	if had >= repliesPerHour {
		h.Detail = fmt.Sprintf("%s Not answered: %s has had %d replies in the last hour.", h.Detail, c.phone, had)
		h.Reply = ""
		return h, nil
	}
	return h, c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		c.texts.Queue(ctx, tx, notify.Text{
			TenantID: c.driver.TenantID, ShipmentID: shipmentID, Phone: c.phone, Body: h.Reply,
			Purpose: notify.DriverReply,
		})
		return nil
	})
}
