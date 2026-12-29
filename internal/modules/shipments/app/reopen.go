package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

// Reopen brings back a load that was cancelled by mistake. Its driver gets it
// back if they could be given it now; otherwise it waits for another.
func (d *Dispatch) Reopen(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected,
) (shipments.Shipment, error) {
	var now shipments.Shipment
	err := d.dispatch(ctx, by, func(ctx context.Context, c dispatching) error {
		was, err := c.hold(ctx, id, expected)
		if err != nil {
			return err
		}
		if !domain.CanReopen(was.Status) {
			return apperror.Conflict("Only a cancelled shipment can be reopened.")
		}
		if was.AnonymisedAt != nil {
			return shipments.ErrAnonymised
		}
		if err := c.requireWritable(ctx); err != nil {
			return err
		}
		now, err = c.reopen(ctx, was)
		return err
	})
	return now, err
}

func (c dispatching) reopen(ctx context.Context, was shipments.Shipment) (shipments.Shipment, error) {
	without, err := c.leaveDriver(ctx, was)
	if err != nil {
		return shipments.Shipment{}, err
	}
	to := domain.StatusPending
	if was.DriverID != nil && without == "" {
		to = domain.StatusAssigned
	}
	now, err := store.New(c.tx).SetShipmentStatus(ctx, store.SetShipmentStatusParams{
		ID: was.ID, TenantID: c.company.ID, Status: to, ChangedAt: &c.now,
	})
	if err != nil {
		return shipments.Shipment{}, fmt.Errorf("reopen a load: %w", err)
	}
	happened := shipments.Change{
		Type: "status_changed", From: was.Status, To: to, Note: "Reopened", Public: true,
	}
	if now.DriverID != nil {
		happened.DriverID, happened.VisibleToDriver = *now.DriverID, true
	}
	if err := c.record(ctx, now, happened); err != nil || without == "" {
		return now, err
	}
	return now, c.record(ctx, now, shipments.Change{
		Type: "unassigned", From: was.Status, To: to, PreviousDriverID: *was.DriverID,
		Note: "Reopened without the driver. " + without,
	})
}

// leaveDriver takes a cancelled load's driver off it when they can't be given it
// again, and says why they can't; empty when they can, or there is none.
func (c dispatching) leaveDriver(ctx context.Context, was shipments.Shipment) (why string, err error) {
	if was.DriverID == nil {
		return "", nil
	}
	_, err = c.driver(ctx, was.DriverID.String(), loadOf(was))
	if err == nil {
		return "", nil
	}
	refused, ok := apperror.As(err)
	if !ok {
		return "", err
	}
	_, err = c.setCrew(ctx, store.SetShipmentAssignmentParams{ID: was.ID, Status: was.Status})
	return refused.Message, err
}
