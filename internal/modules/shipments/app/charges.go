package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// Charge is a line of what a load's customer is charged. A discount is negative.
type Charge struct {
	ID          uuid.UUID
	Description string
	Santim      int64
	AddedAt     time.Time
}

// Charges are a load's charges, in the order they were added, and their total.
func (p *Papers) Charges(ctx context.Context, tenantID, load uuid.UUID) (charges []Charge, total int64, err error) {
	rows, err := store.New(p.db).ListShipmentCharges(ctx, store.ListShipmentChargesParams{
		TenantID: tenantID, ShipmentID: load,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list a load's charges: %w", err)
	}
	charges = make([]Charge, len(rows))
	for i, c := range rows {
		charges[i] = Charge{ID: c.ID, Description: c.Description, Santim: c.AmountSantim, AddedAt: c.CreatedAt}
		total += c.AmountSantim
	}
	return charges, total, nil
}

// AddCharge adds a line to what a load's customer is charged.
func (p *Papers) AddCharge(
	ctx context.Context, by identity.Actor, load uuid.UUID, description string, santim int64,
) error {
	description, err := domain.CheckCharge(description, santim)
	if err != nil {
		return err
	}
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if _, err := p.loads.Get(ctx, tx, by.TenantID, load); err != nil {
			return err
		}
		if err := p.standing.RequireWritable(ctx, tx, by.TenantID); err != nil {
			return err
		}
		q := store.New(tx)
		n, err := q.CountShipmentCharges(ctx, store.CountShipmentChargesParams{TenantID: by.TenantID, ShipmentID: load})
		if err != nil {
			return fmt.Errorf("count a load's charges: %w", err)
		}
		if n >= domain.MaxChargesPerShipment {
			return domain.ErrTooManyCharges
		}
		if _, err := q.CreateShipmentCharge(ctx, store.CreateShipmentChargeParams{
			TenantID: by.TenantID, ShipmentID: load, Description: description, AmountSantim: santim,
			CreatedBy: database.OrNull(by.UserID),
		}); err != nil {
			return fmt.Errorf("add a charge: %w", err)
		}
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "charge_added", EntityType: onLoad, EntityID: load,
			NewValue: map[string]any{"description": description, "amount_santim": santim},
		}.By(by))
		return nil
	})
}

// RemoveCharge removes a line from a load's charges.
func (p *Papers) RemoveCharge(ctx context.Context, by identity.Actor, load, id uuid.UUID) error {
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		n, err := store.New(tx).DeleteShipmentCharge(ctx, store.DeleteShipmentChargeParams{
			TenantID: by.TenantID, ShipmentID: load, ID: id,
		})
		if err != nil {
			return fmt.Errorf("remove a charge: %w", err)
		}
		if n == 0 {
			return apperror.NotFound("Charge not found.")
		}
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "charge_removed", EntityType: onLoad, EntityID: load, OldValue: map[string]any{"charge": id},
		}.By(by))
		return nil
	})
}
