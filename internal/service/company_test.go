package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// countingConn plays Postgres with one company in it, and counts how often it
// is read.
type countingConn struct {
	database.Conn
	id    uuid.UUID
	reads int
}

func (c *countingConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: GetTenant ") {
		c.reads++
	}
	return c
}

func (c *countingConn) Scan(to ...any) error {
	*to[0].(*uuid.UUID) = c.id
	*to[1].(*string) = "Abay Freight"
	return nil
}

// recordingHistory is the shipments module, keeping the changes recorded.
type recordingHistory struct {
	shipments.Shipments
	changes []shipments.Change
}

func (h *recordingHistory) Record(_ context.Context, _ *database.Tx, _ identity.Actor, _ shipments.Shipment, c shipments.Change) (bool, error) {
	h.changes = append(h.changes, c)
	return true, nil
}

// TestCompanyReadOncePerTransaction (audit D9): a transaction reads its
// company once, and each change it records carries it, so the subscribers
// that run in the transaction don't read it again.
func TestCompanyReadOncePerTransaction(t *testing.T) {
	ctx := context.Background()
	id := uuid.UUID{1}
	conn, history := &countingConn{id: id}, &recordingHistory{}
	s := &ShipmentService{core: &core{shipmentData: history, log: logger.Discard(), now: time.Now}}
	q := db.New(conn)
	tx := &database.Tx{}

	if _, err := s.tenantIn(ctx, q, tx, id); err != nil { // as Create and Assign do
		t.Fatal(err)
	}
	sh := shipments.Shipment{ID: uuid.UUID{2}, TenantID: id}
	for _, kind := range []string{"created", "assigned"} {
		if err := s.event(ctx, q, tx, Actor{}, sh, shipments.Change{Type: kind}); err != nil {
			t.Fatal(err)
		}
	}
	if conn.reads != 1 {
		t.Errorf("the company was read %d times in one transaction, want 1", conn.reads)
	}
	for _, c := range history.changes {
		if c.Company.ID != id || c.Company.Name != "Abay Freight" {
			t.Errorf("%s doesn't carry the company: %+v", c.Type, c.Company)
		}
	}

	// Another transaction reads it afresh.
	if _, err := s.tenantIn(ctx, q, &database.Tx{}, id); err != nil {
		t.Fatal(err)
	}
	if conn.reads != 2 {
		t.Errorf("a new transaction read the company %d times in all, want 2", conn.reads)
	}
}
