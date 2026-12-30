package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/store"
)

// Latest is an entry of a load's history, with the load's number.
type Latest struct {
	shipments.Event
	TrackingNumber string
}

// Latest is what last happened to a company's loads, newest first.
func (b *Board) Latest(ctx context.Context, tenantID uuid.UUID, most int) ([]Latest, error) {
	rows, err := store.New(b.db).ListLatestEvents(ctx, store.ListLatestEventsParams{
		TenantID: tenantID, Limit: int32(most), //nolint:gosec // a page's length
	})
	if err != nil {
		return nil, fmt.Errorf("what last happened: %w", err)
	}
	out := make([]Latest, len(rows))
	for i, r := range rows {
		out[i] = Latest{Event: r.ShipmentEvent, TrackingNumber: r.TrackingNumber}
	}
	return out, nil
}

// DeliveredToday is how many loads were delivered since the day began, where the companies
// are.
func (b *Board) DeliveredToday(ctx context.Context, tenantID uuid.UUID) (int, error) {
	now := b.today()
	began := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	n, err := b.loads.CountDeliveredSince(ctx, b.db, shipments.DeliveredSince{TenantID: tenantID, ActualDelivery: &began})
	if err != nil {
		return 0, fmt.Errorf("count what was delivered today: %w", err)
	}
	return int(n), nil
}
