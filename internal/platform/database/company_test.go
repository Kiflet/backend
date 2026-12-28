package database

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestBegin(t *testing.T) {
	for want, o := range map[string]pgx.TxOptions{
		"BEGIN": {},
		"BEGIN ISOLATION LEVEL repeatable read read only":         {IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		"BEGIN ISOLATION LEVEL serializable read only deferrable": {IsoLevel: pgx.Serializable, AccessMode: pgx.ReadOnly, DeferrableMode: pgx.Deferrable},
	} {
		if got := begin(o); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Whose work it is: the last one said, and no one until someone says.
func TestScope(t *testing.T) {
	us := uuid.UUID{1}
	ctx := context.Background()
	if scopeOf(ctx).said() {
		t.Error("a context that says nothing has a scope")
	}
	if s := scopeOf(ForCompany(ctx, us)); !s.said() || s.every || s.company != us {
		t.Errorf("a company's: %+v", s)
	}
	if s := scopeOf(ForEveryCompany(ForCompany(ctx, us))); !s.every || s.company != uuid.Nil {
		t.Errorf("every company's, within one's: %+v", s)
	}
	// No company is not every company.
	if scopeOf(ForCompany(ctx, uuid.Nil)).said() || scopeOf(ForCompany(ForEveryCompany(ctx), uuid.Nil)).said() {
		t.Error("work for a company that has no ID is let through")
	}
}

func TestRefuse(t *testing.T) {
	for sql, want := range map[string]string{"-- name: ListAlerts :many\nSELECT 1": "ListAlerts: ", "SELECT 1": "a query: "} {
		err := refuse(sql)
		if !errors.Is(err, ErrNoCompany) || err.Error() != want+ErrNoCompany.Error() {
			t.Errorf("%q: %v", sql, err)
		}
	}
}
