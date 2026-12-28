package database

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Tx is a transaction that Pool.InTx runs. It is a Conn, so stores and other
// modules write in it, and it keeps what is to happen as it commits. It
// belongs to one goroutine, as its connection does.
type Tx struct {
	Conn
	kept   map[any]any
	before []func(context.Context) error
	after  []func()
}

// BeforeCommit adds f to run at the end of the transaction, after those added
// before it, for what is written once however often it was asked for, or takes
// its locks last. An error from f undoes the transaction.
func (tx *Tx) BeforeCommit(f func(ctx context.Context) error) {
	tx.before = append(tx.before, f)
}

// AfterCommit adds f to run once the transaction has committed, after those
// added before it, for what must not happen for a change that was undone:
// live updates, waking a sender, deleting a file. It is lost if the process
// ends in between.
func (tx *Tx) AfterCommit(f func()) {
	tx.after = append(tx.after, f)
}

// Once is what first returned when it was called with key in this
// transaction, which is the first time only. Each package has a type of its
// own for its keys, as with context.WithValue.
func Once[T any](tx *Tx, key any, first func() T) T {
	if v, ok := tx.kept[key].(T); ok {
		return v
	}
	v := first()
	if tx.kept == nil {
		tx.kept = map[any]any{}
	}
	tx.kept[key] = v
	return v
}

// InTx runs fn in a transaction, confined to the company ctx names, and
// commits it if fn returns nil.
func (p *Pool) InTx(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	t, err := p.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	return Run(ctx, t, fn)
}

// Run runs fn in t, which has just begun, and ends it. It is InTx's, and lets
// a test run what needs a Tx without Postgres.
func Run(ctx context.Context, t pgx.Tx, fn func(ctx context.Context, tx *Tx) error) error {
	defer t.Rollback(ctx) //nolint:errcheck // does nothing after the commit
	tx := &Tx{Conn: t}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	// By index: one of them may add another.
	for i := 0; i < len(tx.before); i++ {
		if err := tx.before[i](ctx); err != nil {
			return err
		}
	}
	if err := t.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	for _, f := range tx.after {
		f()
	}
	return nil
}

// Snapshot runs read in a read-only transaction that sees the database as it
// was at its first query, for reads that must agree with each other.
func (p *Pool) Snapshot(ctx context.Context, read func(ctx context.Context, conn Conn) error) error {
	t, err := p.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer t.Rollback(ctx) //nolint:errcheck // does nothing after the commit
	if err := read(ctx, t); err != nil {
		return err
	}
	return t.Commit(ctx)
}
