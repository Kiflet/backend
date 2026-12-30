package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/work"
)

// Follow writes the messages that a change in a load's history calls for, in the
// transaction of the change, and has them sent once that is committed. It subscribes to
// shipment.* on the bus.
func (w *Webhooks) Follow(ctx context.Context, tx *database.Tx, e events.Event) error {
	m, ok := e.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("%s carries %T, not a shipments.Changed", e.Type, e.Payload)
	}
	kinds := domain.EventsOf(m.Change)
	if len(kinds) == 0 {
		return nil
	}
	about := domain.AboutShipment(m, w.Site)
	var queued []uuid.UUID
	for _, kind := range kinds {
		body, err := domain.Body(kind, m.OccurredAt, about)
		if err != nil {
			return fmt.Errorf("write the webhook %s: %w", kind, err)
		}
		ids, err := store.New(tx).QueueMessages(ctx, store.QueueMessagesParams{
			TenantID: m.Shipment.TenantID, ShipmentID: m.Shipment.ID,
			EventID: uuid.New(), EventType: kind, Payload: body,
		})
		if err != nil {
			return fmt.Errorf("queue the webhook %s: %w", kind, err)
		}
		queued = append(queued, ids...)
	}
	if len(queued) > 0 {
		tx.AfterCommit(func() { w.Work.Give(ctx, work.Webhooks, queued) })
	}
	return nil
}

// MessagesPage is a page of what a webhook was sent.
type MessagesPage struct {
	Messages []domain.Message
	// More is true when there are older ones.
	More bool
}

// Messages are those to a webhook, the newest first.
func (w *Webhooks) Messages(ctx context.Context, tenantID, id uuid.UUID, page, length int) (MessagesPage, error) {
	to, err := w.Get(ctx, tenantID, id)
	if err != nil {
		return MessagesPage{}, err
	}
	limit, offset := database.Page(page, length)
	rows, err := store.New(w.DB).ListMessages(ctx, store.ListMessagesParams{
		EndpointID: id, TenantID: tenantID, RowLimit: limit + 1, RowOffset: offset,
	})
	if err != nil {
		return MessagesPage{}, fmt.Errorf("what a webhook was sent: %w", err)
	}
	out := MessagesPage{More: len(rows) > int(limit)}
	if out.More {
		rows = rows[:limit]
	}
	out.Messages = make([]domain.Message, len(rows))
	for i, r := range rows {
		out.Messages[i] = messageOf(r, to.Active)
	}
	return out, nil
}

// messageOf is a message to a webhook that is active, or paused.
func messageOf(r store.ListMessagesRow, active bool) domain.Message {
	m := domain.Message{
		ID: r.ID, EventID: r.EventID, Event: r.EventType, State: domain.StateOf(r.Status, int(r.Attempts), active),
		At: r.CreatedAt, Payload: r.Payload, Attempts: int(r.Attempts), Status: r.ResponseStatus,
		Response: r.ResponseBody, TookMs: r.DurationMs, Error: r.LastError,
	}
	if r.ShipmentID != nil {
		m.Load = &domain.Load{ID: *r.ShipmentID, TrackingNumber: database.OrZero(r.TrackingNumber)}
	}
	if m.State == domain.Retrying {
		m.NextAttemptAt = &r.NextAttemptAt
	}
	return m
}

// SendTest sends a webhook a message to try it with, whatever it asked for.
func (w *Webhooks) SendTest(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	to, err := w.Get(ctx, by.TenantID, id)
	if err != nil {
		return err
	}
	body, err := domain.Body(domain.Test, w.Now(), map[string]string{
		"message": "A test from " + w.Product + ", sent from the webhook's page by " + by.Name + ".",
	})
	if err != nil {
		return fmt.Errorf("write a test: %w", err)
	}
	message, err := store.New(w.DB).QueueMessageTo(ctx, store.QueueMessageToParams{
		TenantID: by.TenantID, EndpointID: to.ID, EventID: uuid.New(), EventType: domain.Test, Payload: body,
	})
	if err != nil {
		return fmt.Errorf("queue a test: %w", err)
	}
	w.Work.Give(ctx, work.Webhooks, []uuid.UUID{message})
	return nil
}

// SendAgain sends a message that is over once more, from the start of its tries (FR-047
// AC-047.4).
func (w *Webhooks) SendAgain(ctx context.Context, by identity.Actor, id, message uuid.UUID) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	_, err := store.New(w.DB).SendMessageAgain(ctx, store.SendMessageAgainParams{
		ID: message, TenantID: by.TenantID, EndpointID: id,
	})
	if err := found(err, domain.ErrNoMessage, "send a message again"); err != nil {
		return err
	}
	w.Work.Give(ctx, work.Webhooks, []uuid.UUID{message})
	return nil
}
