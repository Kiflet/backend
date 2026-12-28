package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// databaseWait is how long a command waits for the database to come up,
	// so that the two can start together.
	databaseWait = 60 * time.Second
	// databaseRetry is how long it waits between tries.
	databaseRetry = 2 * time.Second
)

// withPool runs fn with a pool of connections to the database.
func withPool(ctx context.Context, cfg *config.Config, log *slog.Logger, fn func(*pgxpool.Pool) error) error {
	pool, err := connect(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	return fn(pool)
}

// withMigrated is withPool, on a database whose migrations are applied.
func withMigrated(ctx context.Context, cfg *config.Config, log *slog.Logger, fn func(*pgxpool.Pool) error) error {
	return withPool(ctx, cfg, log, func(pool *pgxpool.Pool) error {
		if err := migrate(ctx, cfg, pool, log); err != nil {
			return err
		}
		return fn(pool)
	})
}

func connect(ctx context.Context, cfg *config.Config, log *slog.Logger) (*pgxpool.Pool, error) {
	pc, err := database.PoolConfig(cfg.Database.URL)
	if err != nil {
		return nil, err
	}
	pc.MaxConns = int32(cfg.Database.MaxConns) // 5 to 1000 (config)
	pc.MaxConnIdleTime = 5 * time.Minute
	if cfg.Monitoring.TracesTo != "" {
		pc.ConnConfig.Tracer = tracing.Postgres{}
	}
	deadline := time.Now().Add(databaseWait)
	for {
		pool, err := open(ctx, pc)
		if err == nil {
			return pool, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("connect to database: %w", err)
		}
		log.WarnContext(ctx, "database not ready, retrying", logger.Err(err))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(databaseRetry):
		}
	}
}

// open makes a pool whose database answers.
func open(ctx context.Context, pc *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}
