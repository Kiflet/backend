package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Forget removes what the deliveries of loads say of who received them, and is the files of
// their pictures, to remove from storage once conn's transaction commits. When and by whom
// each was delivered stays.
func (*Proofs) Forget(ctx context.Context, conn database.Conn, loads []uuid.UUID) (files []string, err error) {
	q := store.New(conn)
	if files, err = q.RemovePictures(ctx, loads); err != nil {
		return nil, fmt.Errorf("remove deliveries' pictures: %w", err)
	}
	if err := q.ForgetReceivers(ctx, loads); err != nil {
		return nil, fmt.Errorf("remove deliveries' receivers: %w", err)
	}
	return files, nil
}

// Pictures are the files of a company's signatures and photos, those that drivers sent for
// deliveries still to come among them, for whoever deletes the company to remove.
func (*Proofs) Pictures(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error) {
	files, err := store.New(conn).ListTenantFiles(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list a company's pictures: %w", err)
	}
	return files, nil
}
