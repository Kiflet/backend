package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/platform/database"
)

// Proofs is what this package needs of the proof module (proof/app.Proofs), until
// what it does with it has moved to modules.
type Proofs interface {
	// Record keeps a delivery that a driver recorded, and completes its load.
	Record(ctx context.Context, by identity.Actor, said proof.Recorded) error
	// Accepted is the proof that completed a load; nil for a load without one.
	Accepted(ctx context.Context, tenantID, load uuid.UUID) (*proof.Delivery, error)
	// Picture opens a picture of one of a load's proofs.
	Picture(ctx context.Context, tenantID, load, id uuid.UUID, n int) (proof.Picture, error)
	// CountHeld is how many of a load's proofs wait for the office.
	CountHeld(ctx context.Context, conn database.Conn, tenantID, load uuid.UUID) (int, error)
	// Recipients are who signed for the deliveries to each phone before.
	Recipients(
		ctx context.Context, conn database.Conn, tenantID uuid.UUID, phones []string, most int,
	) (map[string][]string, error)
}

// Uploads are the files that drivers' apps upload before the deliveries that use
// them (proof/app.Uploads).
type Uploads interface {
	// Expire removes those that no delivery has used for too long.
	Expire(ctx context.Context) (int, error)
	// TenantKeys are a company's files, to be removed with it.
	TenantKeys(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error)
}
