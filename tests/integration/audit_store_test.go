//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	auditstore "github.com/kiflet/backend/internal/modules/audit/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
	"github.com/kiflet/backend/internal/platform/database"
)

// TestAuditOfAnotherCompany (FR-042): each of the audit module's queries, asked
// by one company, leaves another's log alone. The connection is one that sees
// every company's rows, so that it is the query that keeps them apart, and not
// only the wall in the database.
func TestAuditOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us, them := uuid.MustParse(e.company("Asking Haulage").tenant()), uuid.MustParse(e.company("Asked Haulage").tenant())
	ctx := t.Context()
	log := auditapp.NewLog(slog.New(slog.DiscardHandler))
	log.Write(ctx, pool, audit.Entry{TenantID: them, Action: "settings_updated", EntityType: audit.OnCompany, EntityID: them, IP: "10.9.9.9"})
	count := func(company uuid.UUID) int64 {
		return scalar[int64](t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1`, company)
	}

	rows, err := auditstore.New(pool).ListAuditLogsAfter(ctx, auditstore.ListAuditLogsAfterParams{TenantID: &us, MaxRows: 100})
	if err != nil || int64(len(rows)) != count(us) {
		t.Errorf("our log: %d rows of %d, %v", len(rows), count(us), err)
	}
	for _, r := range rows {
		if r.TenantID == nil || *r.TenantID != us {
			t.Errorf("our log has %s of %v", r.Action, r.TenantID)
		}
	}

	// The operator's search, narrowed to a company, and to what was done to it.
	log.Write(ctx, pool, audit.Entry{Action: "tenant_restored", EntityType: audit.OnCompany, EntityID: them})
	found, err := auditstore.New(pool).SearchAuditLogs(ctx, auditstore.SearchAuditLogsParams{TenantID: &them, MaxRows: 100})
	if err != nil || int64(len(found)) != count(them)+1 {
		t.Errorf("their log and what was done to them: %d rows, want %d, %v", len(found), count(them)+1, err)
	}
	for _, r := range found {
		if database.OrZero(r.TenantID) != them && database.OrZero(r.EntityID) != them {
			t.Errorf("a search for them found %s of %v", r.Action, r.TenantID)
		}
	}

	// A deleted company takes only its own.
	ours := count(us)
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('kiflet.purge', 'on', true)`); err != nil {
			return err
		}
		return log.DeleteTenant(ctx, tx, them)
	})
	if err != nil {
		t.Fatal(err)
	}
	if count(them) != 0 || count(us) != ours {
		t.Errorf("afterwards they have %d and we have %d, want none and %d", count(them), count(us), ours)
	}
}

// inTx is a database whose use cases run in transactions that see every
// company.
type inTx struct{ database.Conn }

func (inTx) InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error {
	t, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	return database.Run(ctx, t, fn)
}

// TestSettingsOfAnotherCompany (FR-037): what a company's admin or the operator
// changes is that company's alone.
func TestSettingsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us, them := uuid.MustParse(e.company("Changing Cargo").tenant()), uuid.MustParse(e.company("Unchanged Cargo").tenant())
	ctx := t.Context()
	companies := tenancyapp.NewCompanies(tenancyapp.CompaniesDeps{
		DB: inTx{pool}, Audit: auditapp.NewLog(slog.New(slog.DiscardHandler)),
	})
	stored := func(company uuid.UUID) string {
		return scalar[string](t, `SELECT to_jsonb(t)::text FROM tenants t WHERE id = $1`, company)
	}
	was := stored(them)

	got, err := companies.ChangeSettings(ctx, identity.Actor{Role: "admin", TenantID: us}, tenancyapp.SettingsChange{
		Apply: func(s *tenancy.Settings) { s.Name, s.TIN = "Changed Cargo", "0012345678" },
	})
	if err != nil || got.ID != us || got.Name != "Changed Cargo" {
		t.Errorf("our settings: %+v, %v", got, err)
	}
	if err := companies.SetActive(ctx, identity.Actor{Role: "platform_admin"}, us, false); err != nil {
		t.Error(err)
	}
	if now := stored(them); now != was {
		t.Errorf("theirs were %s and are %s", was, now)
	}

	missing := uuid.New()
	names, err := companies.Names(ctx, pool, []uuid.UUID{us, missing})
	if err != nil || len(names) != 1 || names[us] != "Changed Cargo" {
		t.Errorf("names: %v, %v", names, err)
	}
	if _, err := companies.Get(ctx, pool, missing); !errors.Is(err, tenancy.ErrNoCompany) {
		t.Errorf("a company there is none of: %v, want %v", err, tenancy.ErrNoCompany)
	}
}
