package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// ToForget are some of the loads, of every company, that finished before a time and still
// hold their customer's details.
func (Service) ToForget(ctx context.Context, conn database.Conn, before time.Time, most int32) ([]uuid.UUID, error) {
	ids, err := store.New(conn).ListLoadsToForget(ctx, store.ListLoadsToForgetParams{Before: before, MaxRows: most})
	if err != nil {
		return nil, fmt.Errorf("list the loads past their keeping: %w", err)
	}
	return ids, nil
}

// Forget removes what loads say of people, and is the files of their documents, to remove
// from storage once conn's transaction commits. What reports count stays, and the charges.
// The transaction must be one that may change the history.
func (Service) Forget(ctx context.Context, conn database.Conn, loads []uuid.UUID) (files []string, err error) {
	q := store.New(conn)
	if files, err = q.RemoveDocuments(ctx, loads); err != nil {
		return nil, fmt.Errorf("remove loads' documents: %w", err)
	}
	if err := q.ForgetWhatWasWritten(ctx, loads); err != nil {
		return nil, fmt.Errorf("remove the details in loads' history: %w", err)
	}
	if err := q.ForgetCustomers(ctx, loads); err != nil {
		return nil, fmt.Errorf("remove loads' customers: %w", err)
	}
	return files, nil
}

// Documents are the files of a company's documents.
func (Service) Documents(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error) {
	files, err := store.New(conn).ListTenantDocumentKeys(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list a company's documents: %w", err)
	}
	return files, nil
}

// Rename changes the name that the history gives someone who has left. The transaction must
// be one that may change the history.
func (Service) Rename(ctx context.Context, conn database.Conn, tenantID, who uuid.UUID, name string) error {
	err := store.New(conn).RenameActor(ctx, store.RenameActorParams{Name: name, ActorID: &who, TenantID: tenantID})
	if err != nil {
		return fmt.Errorf("rename someone in loads' history: %w", err)
	}
	return nil
}
