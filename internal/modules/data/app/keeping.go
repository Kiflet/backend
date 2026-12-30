package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
)

const (
	// atOnce is how many loads one transaction clears, and mostTurns how many of those one
	// call does, so that a first run on years of loads doesn't hold up the other jobs.
	atOnce    = 500
	mostTurns = 20
)

// loads are the companies' loads (shipments/app.Service).
type loads interface {
	ToForget(ctx context.Context, conn database.Conn, before time.Time, most int32) ([]uuid.UUID, error)
	Forget(ctx context.Context, conn database.Conn, loads []uuid.UUID) (files []string, err error)
	Documents(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error)
}

// deliveries are what the drivers recorded of them (proof/app.Proofs).
type deliveries interface {
	Forget(ctx context.Context, conn database.Conn, loads []uuid.UUID) (files []string, err error)
	Pictures(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error)
}

// loadTexts are the texts about them (notify/app.Texts).
type loadTexts interface {
	ForgetLoads(ctx context.Context, conn database.Conn, loads []uuid.UUID) error
}

// Keeping ends the keeping of customers' details (AC-041.2, AC-041.3).
type Keeping struct{ KeepingDeps }

// KeepingDeps are what Keeping needs.
type KeepingDeps struct {
	DB         db
	Loads      loads
	Deliveries deliveries
	Texts      loadTexts
	Files      files
	Log        *slog.Logger
}

// NewKeeping makes Keeping.
func NewKeeping(d KeepingDeps) *Keeping { return &Keeping{d} }

// ForgetCustomers removes the customer's and the receiver's details from the loads, of every
// company, that finished before a time: names, phones, addresses, notes, signatures, photos,
// documents and texts. What reports count stays (AC-041.4), and the charges. It says how many
// loads it cleared.
func (k *Keeping) ForgetCustomers(ctx context.Context, before time.Time) (int, error) {
	cleared := 0
	for range mostTurns {
		ids, err := k.Loads.ToForget(ctx, k.DB, before, atOnce)
		if err != nil {
			return cleared, err
		}
		if len(ids) == 0 {
			break
		}
		if err := k.forget(ctx, ids); err != nil {
			return cleared, err
		}
		cleared += len(ids)
		if len(ids) < atOnce {
			break
		}
	}
	return cleared, nil
}

func (k *Keeping) forget(ctx context.Context, ids []uuid.UUID) error {
	var gone []string
	err := forgetting(ctx, k.DB, func(ctx context.Context, tx *database.Tx) error {
		pictures, err := k.Deliveries.Forget(ctx, tx, ids)
		if err != nil {
			return err
		}
		documents, err := k.Loads.Forget(ctx, tx, ids)
		if err != nil {
			return err
		}
		gone = append(pictures, documents...)
		return k.Texts.ForgetLoads(ctx, tx, ids)
	})
	if err != nil {
		return err
	}
	remove(ctx, k.Files, k.Log, gone)
	return nil
}
