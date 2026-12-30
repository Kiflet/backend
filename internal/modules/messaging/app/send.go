package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/messaging/domain"
	"github.com/kiflet/backend/internal/modules/messaging/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// Send sends a message to every driver on the road (FR-035 AC-035.4). Their app shows
// it on its next sync; a driver whose app hasn't been heard from lately gets it by SMS
// as well, as with a message about one load.
func (b *Broadcasts) Send(ctx context.Context, by identity.Actor, written string) (domain.Sent, error) {
	body, err := domain.Body(written)
	if err != nil {
		return domain.Sent{}, err
	}
	var sent domain.Sent
	err = b.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		drivers, err := onTheRoad(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		if len(drivers) == 0 {
			return apperror.Conflict("No driver has a shipment assigned or on the road right now.")
		}
		kept, err := store.New(tx).CreateBroadcast(ctx, store.CreateBroadcastParams{
			TenantID: by.TenantID, Body: body, SentBy: database.OrNull(by.UserID), SenderName: by.Name,
		})
		if err != nil {
			return fmt.Errorf("a message to every driver: %w", err)
		}
		sent = domain.Sent{ID: kept.ID, Body: body, Sender: by.Name, At: kept.CreatedAt, Drivers: len(drivers)}
		if sent.Texted, err = b.address(ctx, tx, by, sent, drivers); err != nil {
			return err
		}
		return b.tell(ctx, tx, by, sent, drivers)
	})
	if err != nil {
		return domain.Sent{}, err
	}
	return sent, nil
}

// address keeps whom a message goes to, and texts those whose app is quiet. It says how
// many they are.
func (b *Broadcasts) address(
	ctx context.Context, tx *database.Tx, by identity.Actor, m domain.Sent, drivers []domain.Recipient,
) (texted int, err error) {
	company, err := b.companies.Get(ctx, tx, by.TenantID)
	if err != nil {
		return 0, fmt.Errorf("whose drivers a message is to: %w", err)
	}
	q, now := store.New(tx), b.now()
	for _, d := range drivers {
		byText := d.ByText(now)
		if byText {
			b.texts.Queue(ctx, tx, notify.Text{
				TenantID: by.TenantID, Phone: *d.Phone, Purpose: notify.DriverMessage,
				Body: domain.Text(company.Name, by.Name, m.Body),
			})
			texted++
		}
		if err := q.AddBroadcastRecipient(ctx, store.AddBroadcastRecipientParams{
			TenantID: by.TenantID, BroadcastID: m.ID, DriverID: d.ID, BySms: byText,
		}); err != nil {
			return 0, fmt.Errorf("whom a message to every driver is to: %w", err)
		}
	}
	return texted, nil
}

// tell has the rest of the app know that a message was sent, and records who sent it.
func (b *Broadcasts) tell(
	ctx context.Context, tx *database.Tx, by identity.Actor, m domain.Sent, drivers []domain.Recipient,
) error {
	to := make([]uuid.UUID, len(drivers))
	for i, d := range drivers {
		to[i] = d.ID
	}
	if err := b.bus.Publish(ctx, tx, events.Event{
		Type: messaging.BroadcastSent, TenantID: by.TenantID,
		Payload: messaging.Broadcast{ID: m.ID, SenderID: by.UserID, DriverIDs: to},
	}); err != nil {
		return fmt.Errorf("telling of a message to every driver: %w", err)
	}
	b.audit.Write(ctx, tx, audit.Entry{
		Action: "drivers_messaged", EntityType: "broadcast", EntityID: m.ID,
		NewValue: map[string]any{"message": m.Body, "drivers": m.Drivers, "by_sms": m.Texted},
	}.By(by))
	return nil
}
