package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// change is a change to the proofs of a load's delivery as it is being made.
type change struct {
	*Proofs

	tx *database.Tx
	by identity.Actor
	// load is held until the transaction ends.
	load shipments.Shipment
	// company is on every event of the change, for its subscribers
	// (docs/audit-2026-11-19.md, D9).
	company tenancy.Company
}

// change runs do in a transaction that holds the load.
func (p *Proofs) change(
	ctx context.Context, by identity.Actor, load uuid.UUID, do func(context.Context, change) error,
) error {
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		sh, err := p.loads.GetForUpdate(ctx, tx, by.TenantID, load)
		if err != nil {
			return err
		}
		company, err := p.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return fmt.Errorf("the company whose load is delivered: %w", err)
		}
		return do(ctx, change{Proofs: p, tx: tx, by: by, load: sh, company: company})
	})
}

// record keeps what happened in the load's history, and tells the rest of the app.
// sh is the load as it is after it.
func (c change) record(ctx context.Context, sh shipments.Shipment, happened shipments.Change) error {
	happened.Company = c.company
	if happened.OccurredAt.IsZero() {
		happened.OccurredAt = c.now()
	}
	if _, err := c.loads.Record(ctx, c.tx, c.by, sh, happened); err != nil {
		return fmt.Errorf("record %s of a load: %w", happened.Type, err)
	}
	return nil
}

// deliver completes the load, unless it is delivered already.
func (c change) deliver(
	ctx context.Context, sh shipments.Shipment, d shipments.Delivery,
) (shipments.Shipment, error) {
	now, err := c.moves.Deliver(ctx, c.tx, c.by, sh, d)
	if errors.Is(err, shipments.ErrSameStatus) {
		return sh, nil
	}
	return now, err
}
