package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Log is a page of the texts a company sent and received, newest first, and
// how many there are.
func (t *Texts) Log(ctx context.Context, tenantID uuid.UUID, page, length int) ([]domain.LoggedText, int, error) {
	limit, offset := database.Page(page, length)
	rows, err := t.q.ListTexts(ctx, store.ListTextsParams{TenantID: &tenantID, Most: limit, Skip: offset})
	if err != nil {
		return nil, 0, err
	}
	total, err := t.q.CountTexts(ctx, &tenantID)
	if err != nil {
		return nil, 0, err
	}
	texts := make([]domain.LoggedText, len(rows))
	for i, r := range rows {
		texts[i] = loggedText(r)
	}
	return texts, int(total), nil
}

func loggedText(r store.ListTextsRow) domain.LoggedText {
	t := domain.LoggedText{
		ID: r.ID, Incoming: r.Direction == "inbound", Phone: r.Phone, State: domain.StateOf(r.Status, r.Delivery),
		Error: r.LastError, Tries: int(r.Attempts), Parts: int(r.Segments), At: r.CreatedAt,
		ShipmentID: r.ShipmentID, TrackingNumber: database.OrZero(r.TrackingNumber),
	}
	if !r.Sensitive {
		t.Body = &r.Body
	}
	if t.State == domain.State(domain.Delivered) {
		t.DeliveredAt = r.DeliveryAt
	}
	return t
}

// PartsSentSince is how much a company has sent since a time, in SMS parts.
func (t *Texts) PartsSentSince(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, since time.Time,
) (int64, error) {
	return store.New(conn).CountPartsSentSince(ctx, store.CountPartsSentSinceParams{TenantID: &tenantID, Since: &since})
}

// CodesSince is how many codes the whole platform has texted since a time.
func (t *Texts) CodesSince(ctx context.Context, conn database.Conn, since time.Time) (int64, error) {
	return store.New(conn).CountCodesSince(ctx, since)
}

// RequeueStuck queues again the texts whose worker died as it sent them.
func (t *Texts) RequeueStuck(ctx context.Context) error { return t.q.RequeueStuckTexts(ctx) }

// DeleteOld deletes the texts written before a time, and the reports kept
// since before another that never found theirs.
func (t *Texts) DeleteOld(ctx context.Context, before, reportsBefore time.Time) error {
	return errors.Join(t.q.DeleteOldTexts(ctx, before), t.q.DeleteOldEarlyTextReports(ctx, reportsBefore))
}

// Waiting is how many texts wait to be sent, and for how long the oldest has.
func (t *Texts) Waiting(ctx context.Context) (texts int, oldest time.Duration, err error) {
	row, err := t.q.CountWaitingTexts(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("count the texts that wait: %w", err)
	}
	return int(row.Waiting), time.Duration(row.OldestSeconds * float64(time.Second)), nil
}
