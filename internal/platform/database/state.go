package database

import (
	"context"
	"fmt"
	"time"
)

// State is how Postgres is doing, for whoever watches it.
type State struct {
	// Used is the share of the connections it allows that are open, by every process.
	Used float64
	// Following is how many copies are fed from it, and Lag how long after it the one furthest
	// behind has a change.
	Following int
	Lag       time.Duration
}

// Connections are how many of its own the pool has open, and how many of them are at work.
func (p *Pool) Connections() (open, used int) {
	now := p.Stat()
	return int(now.TotalConns()), int(now.AcquiredConns())
}

// StateOf asks Postgres how it is doing.
func StateOf(ctx context.Context, conn Conn) (State, error) {
	var out State
	if err := conn.QueryRow(ctx, `
		SELECT count(*)::float8 /
			(current_setting('max_connections')::int - current_setting('superuser_reserved_connections')::int)
		FROM pg_stat_activity WHERE backend_type = 'client backend'`).Scan(&out.Used); err != nil {
		return State{}, fmt.Errorf("count the open connections: %w", err)
	}
	var seconds float64
	if err := conn.QueryRow(ctx, `
		SELECT count(DISTINCT client_addr), COALESCE(max(EXTRACT(EPOCH FROM replay_lag)), 0)::float8
		FROM pg_stat_replication
		WHERE state = 'streaming' AND application_name = 'walreceiver'`).Scan(&out.Following, &seconds); err != nil {
		return State{}, fmt.Errorf("look at the copies: %w", err)
	}
	out.Lag = time.Duration(seconds * float64(time.Second))
	return out, nil
}

// SchemaVersion is the newest migration that was applied, as goose keeps it.
func SchemaVersion(ctx context.Context, conn Conn) (int64, error) {
	var version int64
	err := conn.QueryRow(ctx,
		"SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied").Scan(&version)
	if err != nil {
		return 0, fmt.Errorf("read the schema's version: %w", err)
	}
	return version, nil
}
