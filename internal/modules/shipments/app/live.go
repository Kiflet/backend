package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
)

// dashboards are those of the companies that are open (live.Updates).
type dashboards interface {
	Send(ctx context.Context, company uuid.UUID, update live.Update)
}

// Live tells a company's dashboards that a load changed.
type Live struct{ dashboards dashboards }

// NewLive makes Live.
func NewLive(d dashboards) Live { return Live{dashboards: d} }

// Changed hears of shipment.* on the bus, after the change is kept. The dashboards are told
// what happened, and fetch what they show again.
func (l Live) Changed(ctx context.Context, ev events.Event) {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return
	}
	l.dashboards.Send(ctx, ev.TenantID, live.Update{Kind: live.Shipment, Data: map[string]any{
		"id":              m.ShipmentID,
		"tracking_number": m.TrackingNumber,
		"status":          m.Status,
		"status_label":    domain.StatusLabel(m.Status),
		"change":          m.Type,
	}})
}
