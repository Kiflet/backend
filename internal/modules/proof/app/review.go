package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

var (
	errReviewed = apperror.Conflict("This delivery record has already been reviewed.")
	errProved   = apperror.Conflict("This shipment already has a proof of delivery. Dismiss this one instead.")
)

// Accept completes a load with a proof of delivery that was held for review, and
// credits the delivery to the driver who recorded it. A cancelled load becomes
// delivered: the signature says that it was. It returns the load as it is after.
func (p *Proofs) Accept(ctx context.Context, by identity.Actor, load, id uuid.UUID) (shipments.Shipment, error) {
	var now shipments.Shipment
	err := p.change(ctx, by, load, func(ctx context.Context, c change) error {
		if c.load.AnonymisedAt != nil {
			return shipments.ErrAnonymised
		}
		held, err := c.held(ctx, id)
		if err != nil {
			return err
		}
		provedBy, err := c.provedBy(ctx)
		if err != nil {
			return err
		}
		if provedBy != nil {
			return errProved
		}
		credited, err := c.credit(ctx, held.DriverID)
		if err != nil {
			return err
		}
		if err := c.review(ctx, id, credited, held, domain.Accepted); err != nil {
			return err
		}
		now, err = c.deliver(ctx, credited, shipments.Delivery{
			ReceivedBy: held.RecipientName, At: held.RecordedAt, Reviewed: true,
			Note: fmt.Sprintf("Delivery by %s accepted on review", held.DriverName),
		})
		return err
	})
	return now, err
}

// Dismiss leaves a load as it is, and keeps the proof on record, as dismissed.
func (p *Proofs) Dismiss(ctx context.Context, by identity.Actor, load, id uuid.UUID) error {
	return p.change(ctx, by, load, func(ctx context.Context, c change) error {
		held, err := c.held(ctx, id)
		if err != nil {
			return err
		}
		return c.review(ctx, id, c.load, held, domain.Dismissed)
	})
}

// held is a proof of the load's delivery that waits for the office.
func (c change) held(ctx context.Context, id uuid.UUID) (store.GetHeldProofRow, error) {
	held, err := store.New(c.tx).GetHeldProof(ctx, store.GetHeldProofParams{
		ID: id, ShipmentID: c.load.ID, TenantID: c.by.TenantID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return held, errReviewed
	}
	if err != nil {
		return held, fmt.Errorf("find a proof held for review: %w", err)
	}
	return held, nil
}

// credit gives the load to the driver who delivered it, if it is another's now, or
// no one's.
func (c change) credit(ctx context.Context, driver uuid.UUID) (shipments.Shipment, error) {
	previous := database.OrZero(c.load.DriverID)
	if previous == driver {
		return c.load, nil
	}
	now, err := c.loads.SetDriver(ctx, c.tx, shipments.DriverChange{
		ID: c.load.ID, TenantID: c.by.TenantID, DriverID: &driver,
	})
	if err != nil {
		return c.load, fmt.Errorf("credit a delivery to its driver: %w", err)
	}
	// The previous driver's app drops the load on its next sync.
	return now, c.record(ctx, now, shipments.Change{
		Type: "assigned", DriverID: driver, PreviousDriverID: previous, Note: "Credited with the delivery",
	})
}

// review writes down what the office made of a proof. sh is the load as it is after
// it.
func (c change) review(
	ctx context.Context, id uuid.UUID, sh shipments.Shipment, held store.GetHeldProofRow, verdict string,
) error {
	err := store.New(c.tx).ReviewProof(ctx, store.ReviewProofParams{
		ID: id, TenantID: c.by.TenantID, Status: verdict, ReviewedBy: database.OrNull(c.by.UserID),
	})
	if err != nil {
		return fmt.Errorf("review a proof of delivery: %w", err)
	}
	about := audit.Entry{
		Action: "pod_dismissed", EntityType: "shipment", EntityID: sh.ID,
		NewValue: map[string]any{"pod_id": id.String()},
	}
	if verdict == domain.Accepted {
		about.Action, about.OldValue = "pod_accepted", map[string]any{"status": sh.Status}
	}
	err = c.record(ctx, sh, shipments.Change{
		Type: string(about.Action), DriverID: held.DriverID, Note: "Received by " + held.RecipientName,
		Details: map[string]any{"pod_id": id.String(), "driver": held.DriverName},
	})
	if err != nil {
		return err
	}
	c.audit.Write(ctx, c.tx, about.By(c.by))
	return nil
}
