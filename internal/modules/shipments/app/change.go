package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// db is database.Pool, as the use cases use it.
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// companies are the companies' settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// changes makes the changes to companies' loads, for all the use cases.
type changes struct {
	db        db
	loads     Service
	companies companies
	now       func() time.Time
	// zone is where the companies are.
	zone *time.Location
}

// change is a change to a company's loads as it is being made.
type change struct {
	tx    *database.Tx
	by    identity.Actor
	loads Service
	// company is read once, for all that the change does: every event of it
	// carries the company to its subscribers (docs/audit-2026-11-19.md, D9).
	company tenancy.Company
	// now is when the change began, and clock what time it is since.
	now   time.Time
	clock func() time.Time
	zone  *time.Location
}

// inTx runs do in a transaction of its own.
func (c changes) inTx(ctx context.Context, by identity.Actor, do func(context.Context, change) error) error {
	return c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		started, err := c.within(ctx, tx, by)
		if err != nil {
			return err
		}
		return do(ctx, started)
	})
}

// within is a change that is part of the transaction of another module's.
func (c changes) within(ctx context.Context, tx *database.Tx, by identity.Actor) (change, error) {
	company, err := c.companies.Get(ctx, tx, by.TenantID)
	if err != nil {
		return change{}, fmt.Errorf("the company whose loads change: %w", err)
	}
	return change{tx: tx, by: by, loads: c.loads, company: company, now: c.now(), clock: c.now, zone: c.zone}, nil
}

// hold is a load about to be changed, held until the transaction ends. It is
// refused at another version than those expected.
func (c change) hold(ctx context.Context, id uuid.UUID, expected versions.Expected) (shipments.Shipment, error) {
	sh, err := c.loads.GetForUpdate(ctx, c.tx, c.company.ID, id)
	if err != nil {
		return shipments.Shipment{}, err
	}
	return sh, expected.Check(sh.Version)
}

// record keeps what happened in the load's history, and tells the rest of the
// app. sh is the load as it is after it.
func (c change) record(ctx context.Context, sh shipments.Shipment, happened shipments.Change) error {
	_, err := c.recordOnce(ctx, sh, happened)
	return err
}

// recordOnce is record, and says whether it is news: false for what a driver's
// app has sent before. What happens now, rather than when the app says, has a
// time of its own, which the history is in the order of.
func (c change) recordOnce(ctx context.Context, sh shipments.Shipment, happened shipments.Change) (bool, error) {
	happened.Company = c.company
	if happened.OccurredAt.IsZero() {
		happened.OccurredAt = c.clock()
	}
	news, err := c.loads.Record(ctx, c.tx, c.by, sh, happened)
	if err != nil {
		return false, fmt.Errorf("record %s of a load: %w", happened.Type, err)
	}
	return news, nil
}
