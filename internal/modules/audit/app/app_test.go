package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
)

// What the queries find is tested on Postgres (tests/integration). Here is
// what is asked of it, and what comes of its answers.

// conn plays Postgres: it keeps what was written, or fails.
type conn struct {
	database.Conn
	wrote [][]any
	err   error
}

func (c *conn) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	c.wrote = append(c.wrote, args)
	return pgconn.CommandTag{}, c.err
}

func (c *conn) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, c.err }

func TestWrite(t *testing.T) {
	var logged bytes.Buffer
	l := NewLog(slog.New(slog.NewTextHandler(&logged, nil)))
	by := identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), IP: "10.0.0.1"}
	vehicle := uuid.New()
	entry := audit.Entry{
		Action: "vehicle_updated", EntityType: "vehicle", EntityID: vehicle, NewValue: map[string]int{"capacity_kg": 9000},
	}.By(by)

	c := &conn{}
	l.Write(t.Context(), c, entry)
	if len(c.wrote) != 1 || logged.Len() != 0 {
		t.Fatalf("wrote %v, logged %s", c.wrote, &logged)
	}
	row := c.wrote[0]
	if id, _ := row[0].(*uuid.UUID); id == nil || *id != by.TenantID {
		t.Errorf("the company: %v, want %v", row[0], by.TenantID)
	}
	if was, _ := row[5].([]byte); was != nil {
		t.Errorf("the old value: %s, want none", was)
	}
	if now, _ := row[6].([]byte); string(now) != `{"capacity_kg":9000}` {
		t.Errorf("the new value: %s", now)
	}
	if agent, _ := row[8].(*string); agent != nil {
		t.Errorf("the browser: %q, want none", *agent)
	}
}

// TestWriteFails: the action stands, and the log says what it lost.
func TestWriteFails(t *testing.T) {
	var logged bytes.Buffer
	l := NewLog(slog.New(slog.NewTextHandler(&logged, nil)))
	down := &conn{err: errors.New("the database is down")}
	l.Write(t.Context(), down, audit.Entry{Action: "login"})
	if got := logged.String(); !strings.Contains(got, "the database is down") || !strings.Contains(got, "action=login") {
		t.Errorf("logged %q", got)
	}

	logged.Reset()
	c := &conn{}
	l.Write(t.Context(), c, audit.Entry{Action: "login", NewValue: func() {}})
	if len(c.wrote) != 1 || c.wrote[0][6].([]byte) != nil {
		t.Errorf("an action whose value has no JSON was written as %v", c.wrote)
	}
	if !strings.Contains(logged.String(), "left out") {
		t.Errorf("nothing said about the value: %q", logged.String())
	}
}

func TestDeleteTenant(t *testing.T) {
	down := errors.New("the database is down")
	l := NewLog(slog.New(slog.DiscardHandler))
	if err := l.DeleteTenant(t.Context(), &conn{err: down}, uuid.New()); !errors.Is(err, down) {
		t.Errorf("%v, want %v", err, down)
	}
}

// TestWhoReads: a company's log is for its admins, and every company's for the
// platform's operator.
func TestWhoReads(t *testing.T) {
	down := errors.New("the database is down")
	r := NewReader(ReaderDeps{DB: &conn{err: down}})
	for _, tt := range []struct {
		role          string
		own, everyone error
	}{
		{"admin", down, identity.ErrNotAllowed},
		// The operator's own account has a log too, which no page shows them.
		{"platform_admin", down, down},
		{"fleet_manager", identity.ErrNotAllowed, identity.ErrNotAllowed},
		{"dispatcher", identity.ErrNotAllowed, identity.ErrNotAllowed},
		{"driver", identity.ErrNotAllowed, identity.ErrNotAllowed},
	} {
		by := identity.Actor{Role: tt.role, TenantID: uuid.New()}
		if _, err := r.Company(t.Context(), by, audit.Place{}); !errors.Is(err, tt.own) {
			t.Errorf("a %s reads their company's: %v, want %v", tt.role, err, tt.own)
		}
		if _, err := r.Search(t.Context(), by, audit.Filter{}); !errors.Is(err, tt.everyone) {
			t.Errorf("a %s reads every company's: %v, want %v", tt.role, err, tt.everyone)
		}
	}
}

func TestPageOf(t *testing.T) {
	at := time.Date(2026, time.December, 29, 9, 0, 0, 0, time.UTC)
	rows := make([]store.AuditLog, pageLength+1)
	for i := range rows {
		rows[i] = store.AuditLog{ID: uuid.New(), Action: "login", CreatedAt: at.Add(-time.Duration(i) * time.Minute)}
	}

	got, next := pageOf(rows[:pageLength])
	if len(got) != pageLength || next != nil {
		t.Errorf("a full last page: %d records, next %v", len(got), next)
	}
	got, next = pageOf(rows)
	last := got[len(got)-1]
	if len(got) != pageLength || next == nil || *next != (audit.Place{At: last.At, ID: last.ID}) {
		t.Errorf("a page before others: %d records, next %v, want just after %v", len(got), next, last.ID)
	}
	if got, next := pageOf(nil); len(got) != 0 || next != nil {
		t.Errorf("an empty log: %v, %v", got, next)
	}
}

func TestWhoIsNamed(t *testing.T) {
	company, person, driver, truck, other := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	records := []audit.Record{
		{TenantID: company, UserID: person, EntityType: audit.OnPerson, EntityID: driver},
		{TenantID: company, UserID: person, EntityType: "vehicle", EntityID: truck},
		{UserID: person, EntityType: audit.OnCompany, EntityID: other},
		{Action: "login_failed", EntityType: audit.OnPerson},
	}
	if got, want := namedIn(records), []uuid.UUID{person, driver, person, person}; !slices.Equal(got, want) {
		t.Errorf("people: %v, want %v", got, want)
	}
	if got, want := companiesIn(records), []uuid.UUID{company, company, other}; !slices.Equal(got, want) {
		t.Errorf("companies: %v, want %v", got, want)
	}
}
