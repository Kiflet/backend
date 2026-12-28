package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/migrations"
)

// migrateOnly is `server migrate`.
func migrateOnly(ctx context.Context, cfg *config.Config, log *slog.Logger, _ []string) error {
	return withMigrated(ctx, cfg, log, func(*pgxpool.Pool) error { return nil })
}

// migrateLockKey is the advisory lock instances starting together take in
// turn, so that only the first applies the migrations. Arbitrary, and
// unlike the jobs' key.
const migrateLockKey = 7_311_043

// migrate applies what is pending, past PgBouncer: the lock is a session's,
// and so may be what a migration sets.
func migrate(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	direct, err := database.NewDirect(cfg.Database.DirectURL, pool)
	if err != nil {
		return err
	}
	lock, err := direct.Open(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer lock.Close(context.WithoutCancel(ctx)) // closing, which frees the lock
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_lock($1)", migrateLockKey); err != nil {
		return fmt.Errorf("migrate: wait for another instance: %w", err)
	}

	db := direct.DB()
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	before, err := goose.GetDBVersionContext(ctx, db)
	if err != nil {
		return fmt.Errorf("migrate: the version before: %w", err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	after, err := goose.GetDBVersionContext(ctx, db)
	if err != nil {
		return fmt.Errorf("migrate: the version after: %w", err)
	}
	if after != before {
		log.InfoContext(ctx, "database migrated", slog.Int64("from", before), slog.Int64("to", after))
	}
	return nil
}
