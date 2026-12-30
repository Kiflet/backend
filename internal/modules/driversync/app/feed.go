// Package app is the driversync module's use cases, on Postgres: Feed is what each
// driver's phone must hear of, Phones are the phones and what they report of themselves,
// and Sync is a phone's round trip.
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// feedRetention is how long entries are kept. A phone whose cursor is older gets a full
// download.
const feedRetention = 30 * 24 * time.Hour

// Feed is what the drivers' phones must hear of.
type Feed struct {
	conn database.Conn
	now  func() time.Time
}

// NewFeed makes the Feed. It writes the entries for what happens to loads and for the
// messages to every driver itself, from the bus.
func NewFeed(conn database.Conn, bus events.Bus, now func() time.Time) *Feed {
	f := &Feed{conn: conn, now: now}
	bus.Within("shipment.*", f.loadChanged)
	bus.Within(messaging.BroadcastSent, f.broadcastSent)
	return f
}

func (f *Feed) loadChanged(_ context.Context, tx *database.Tx, e events.Event) error {
	m, ok := e.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("the drivers' feed: %s carries a %T", e.Type, e.Payload)
	}
	add(tx, domain.EntriesOf(m))
	return nil
}

func (f *Feed) broadcastSent(_ context.Context, tx *database.Tx, e events.Event) error {
	m, ok := e.Payload.(messaging.Broadcast)
	if !ok {
		return fmt.Errorf("the drivers' feed: %s carries a %T", e.Type, e.Payload)
	}
	entries := make([]domain.Entry, len(m.DriverIDs))
	for i, driver := range m.DriverIDs {
		entries[i] = domain.Entry{
			TenantID: e.TenantID, DriverID: driver, Kind: domain.KindBroadcast, Ref: m.ID, Op: domain.OpUpsert,
		}
	}
	add(tx, entries)
	return nil
}

// pending are the entries that a transaction has added so far.
type pending struct{ entries []domain.Entry }

type pendingKey struct{}

// add has entries written as the transaction ends, all of them together, so that the feed
// adds no deadlock.
func add(tx *database.Tx, entries []domain.Entry) {
	if len(entries) == 0 {
		return
	}
	p := database.Once(tx, pendingKey{}, func() *pending {
		p := &pending{}
		tx.BeforeCommit(func(ctx context.Context) error { return write(ctx, tx, p.entries) })
		return p
	})
	p.entries = append(p.entries, entries...)
}

// write numbers and writes entries, a driver at a time.
func write(ctx context.Context, conn database.Conn, entries []domain.Entry) error {
	q := store.New(conn)
	for _, its := range domain.ByDriver(entries) {
		p := store.AddFeedEntriesParams{DriverID: its[0].DriverID, TenantID: its[0].TenantID}
		for _, e := range its {
			p.Kinds = append(p.Kinds, string(e.Kind))
			p.RefIds = append(p.RefIds, e.Ref)
			p.Ops = append(p.Ops, string(e.Op))
			p.Reasons = append(p.Reasons, e.Reason)
		}
		if err := q.AddFeedEntries(ctx, p); err != nil {
			return fmt.Errorf("a driver's feed: %w", err)
		}
	}
	return nil
}

// head is where a driver's feed stands; zero for a driver with no entries yet.
func head(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) (domain.Head, error) {
	h, err := store.New(conn).GetFeedHead(ctx, store.GetFeedHeadParams{DriverID: driverID, TenantID: tenantID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Head{}, fmt.Errorf("where a driver's feed stands: %w", err)
	}
	return domain.Head{Seq: h.Seq, PrunedThrough: h.PrunedThrough}, nil
}

// after are a driver's entries after a number, in order, at most so many.
func after(
	ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID, seq int64, most int32,
) ([]domain.Item, error) {
	rows, err := store.New(conn).ListFeedEntries(ctx, store.ListFeedEntriesParams{
		DriverID: driverID, TenantID: tenantID, After: seq, MaxEntries: most,
	})
	if err != nil {
		return nil, fmt.Errorf("a driver's feed: %w", err)
	}
	items := make([]domain.Item, len(rows))
	for i, r := range rows {
		items[i] = domain.Item{
			Seq: r.Seq, Kind: domain.Kind(r.Kind), Ref: r.RefID, Op: domain.Op(r.Op), Reason: r.Reason,
		}
	}
	return items, nil
}

// DeleteOld deletes every company's entries past keeping, and says how many.
func (f *Feed) DeleteOld(ctx context.Context) (int64, error) {
	n, err := store.New(f.conn).PruneFeed(ctx, f.now().Add(-feedRetention))
	if err != nil {
		return 0, fmt.Errorf("old entries of the drivers' feeds: %w", err)
	}
	return n, nil
}
