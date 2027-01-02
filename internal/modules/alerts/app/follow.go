package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// Follow closes and raises the alerts that a change in a load's history calls for, in the
// transaction of the change. It subscribes to shipment.* on the bus.
func (a *Alerts) Follow(ctx context.Context, tx *database.Tx, e events.Event) error {
	m, ok := e.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("%s carries %T, not a shipments.Changed", e.Type, e.Payload)
	}
	answer := domain.AnswerTo(m, a.Zone)
	if err := a.settle(ctx, tx, m.Shipment, answer); err != nil {
		return err
	}
	for _, alert := range answer.Raises {
		if err := a.Raise(ctx, tx, alert); err != nil {
			return err
		}
	}
	return nil
}

// settle closes the load's open alerts that the change settles.
func (a *Alerts) settle(ctx context.Context, tx *database.Tx, sh shipments.Shipment, answer domain.Answer) error {
	settled := answer.Settles
	if len(answer.OnceReviewed) > 0 {
		waiting, err := a.Deliveries.CountHeld(ctx, tx, sh.TenantID, sh.ID)
		if err != nil {
			return err
		}
		if waiting == 0 {
			settled = slices.Concat(settled, answer.OnceReviewed)
		}
	}
	if len(settled) == 0 {
		return nil
	}
	err := store.New(tx).AcknowledgeShipmentAlerts(ctx, store.AcknowledgeShipmentAlertsParams{
		TenantID: sh.TenantID, ShipmentID: &sh.ID, AlertTypes: settled,
	})
	if err != nil {
		return fmt.Errorf("close a load's alerts: %w", err)
	}
	return nil
}
