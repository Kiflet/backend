// Package app is the data module's use cases, on Postgres and the files' storage: Exports are
// the downloads, People the removal of someone's details, Keeping the end of the keeping
// period, and Companies the deletion of one.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/storage"
)

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// auditLog records who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
	DeleteTenant(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error
}

// files are where the pictures and the documents are (pkg/storage.Storage).
type files interface {
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// forgetting runs fn in a transaction that may change what is append-only: the audit log and
// the loads' history. Nothing else may, so that both can be relied on.
func forgetting(ctx context.Context, on db, fn func(ctx context.Context, tx *database.Tx) error) error {
	return on.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := store.New(tx).AllowForgetting(ctx); err != nil {
			return fmt.Errorf("allow the history to change: %w", err)
		}
		return fn(ctx, tx)
	})
}

// remove deletes files whose records have gone. One that stays behind is only logged: what
// named it can't come back.
func remove(ctx context.Context, from files, log *slog.Logger, keys []string) {
	for _, key := range keys {
		if err := from.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrFileNotFound) {
			log.WarnContext(ctx, "a file whose record has gone stays", logger.Err(err), slog.String("key", key))
		}
	}
}
