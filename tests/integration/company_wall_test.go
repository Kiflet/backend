//go:build integration

package integration

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/platform/database"
)

// noCompany are the tables without a tenant_id: why, and what a company's
// work may do with them. The rest of it, Postgres refuses.
var noCompany = map[string]struct{ why, may string }{
	"goose_db_version":   {"the migrations", ""},
	"invoice_counters":   {"the last invoice number of each year, which companies share", "INSERT SELECT UPDATE"},
	"job_leases":         {"which process runs a timed job", ""},
	"job_runs":           {"when each timed job ran", ""},
	"pending_signups":    {"companies that aren't yet", ""},
	"processed_messages": {"what the queues have delivered", ""},
	"sms_early_reports":  {"a provider's report on a text not yet known", ""},
	"sms_opt_outs":       {"a phone that wants no texts, from any company", ""},
	"spatial_ref_sys":    {"PostGIS's own", "SELECT"},
	"sync_metadata":      {"a driver's, whose company is the driver's: its policy asks users", "DELETE INSERT SELECT UPDATE"},
	"tenants":            {"the companies themselves, by id", "DELETE INSERT SELECT UPDATE"},
	"verification_codes": {"a code for a phone, before anyone has signed in", ""},
}

// TestEveryTableIsWalledOff (FR-005): row-level security confines a company's
// work to its own rows of every table that has a company, and one without is
// listed above with what a company's work may do there. A new table that is
// neither fails here.
func TestEveryTableIsWalledOff(t *testing.T) {
	rows, err := pool.Query(context.Background(), `
		SELECT c.relname, c.relrowsecurity,
			EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped),
			COALESCE((SELECT string_agg(p.polname || ' ' || p.polcmd::text || ' ' || pg_get_expr(p.polqual, p.polrelid), '; ') FROM pg_policy p WHERE p.polrelid = c.oid), ''),
			COALESCE((SELECT string_agg(priv, ' ' ORDER BY priv) FROM unnest(ARRAY['DELETE', 'INSERT', 'SELECT', 'TRUNCATE', 'UPDATE']) priv
				WHERE has_table_privilege('kiflet_company', c.oid, priv)), '')
		FROM pg_class c
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	type table struct {
		name           string
		walled, tenant bool
		policy, may    string
	}
	tables, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (table, error) {
		var x table
		return x, r.Scan(&x.name, &x.walled, &x.tenant, &x.policy, &x.may)
	})
	if err != nil {
		t.Fatal(err)
	}
	company := 0
	for _, x := range tables {
		if x.tenant {
			company++
			want := "company * (tenant_id = ( SELECT (current_setting('kiflet.company'::text))::uuid AS current_setting))"
			if !x.walled || x.policy != want {
				t.Errorf("%s has a tenant_id but isn't walled off (policy %q): add SELECT wall_off('%s') to its migration", x.name, x.policy, x.name)
			}
			if x.may != "DELETE INSERT SELECT UPDATE" {
				t.Errorf("a company's work may %q on %s", x.may, x.name)
			}
			continue
		}
		known, ok := noCompany[x.name]
		if !ok {
			t.Errorf("%s has no tenant_id: give it one, or say in noCompany why not and what a company's work may do with it", x.name)
			continue
		}
		if x.may != known.may {
			t.Errorf("a company's work may %q on %s, want %q (%s)", x.may, x.name, known.may, known.why)
		}
	}
	if company < 30 {
		t.Errorf("found only %d tables with a company", company)
	}

	// A view, or a function that runs as its owner, would go around the wall.
	around := all[string](t, `
		SELECT 'view ' || c.relname FROM pg_class c
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('v', 'm')
			AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
		UNION ALL
		SELECT 'function ' || p.proname FROM pg_proc p
		WHERE p.pronamespace = 'public'::regnamespace AND p.prosecdef
			AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')`)
	if len(around) > 0 {
		t.Errorf("these go around the wall: %v", around)
	}
}

// all are the values of a query's one column.
func all[T any](t *testing.T, sql string, args ...any) []T {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAForgottenCompany (FR-005): a query that names no company, or the wrong
// one, finds and changes only the rows of the company whose work it is, on a
// direct connection and through PgBouncer.
func TestAForgottenCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Ours Transport"), e.company("Theirs Transport")
	driver, _, _ := theirs.addDriver("Hana Girma")
	for range 3 {
		theirs.book("Addis Ababa", "Mekelle", driver)
	}
	mine, _ := ours.book("Addis Ababa", "Adama", "")
	var us, them pgtype.UUID
	if err := errors.Join(us.Scan(ours.tenant()), them.Scan(theirs.tenant())); err != nil {
		t.Fatal(err)
	}
	one := func(t *testing.T, address string) *pgxpool.Pool {
		// One connection, so that what a query leaves on it would show.
		c, err := pgxpool.ParseConfig(address)
		if err != nil {
			t.Fatal(err)
		}
		c.MaxConns = 1
		p, err := pgxpool.NewWithConfig(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	t.Run("direct", func(t *testing.T) { forgets(t, one(t, directURL), us, them, mine) })
	t.Run("pgbouncer", func(t *testing.T) {
		forgets(t, one(t, bouncerPool(t).Config().ConnString()), us, them, mine)
	})
}

func forgets(t *testing.T, raw *pgxpool.Pool, us, them pgtype.UUID, mine string) {
	p, ctx := database.Guard(raw, nil), context.Background()
	our, every := database.ForCompany(ctx, us), database.ForEveryCompany(ctx)
	number := func(conn database.Conn, ctx context.Context, sql string, args ...any) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	const loads = `SELECT count(*) FROM shipments`
	owner := func() {
		t.Helper()
		var role, company string
		if err := raw.QueryRow(ctx, `SELECT current_user, COALESCE(current_setting('kiflet.company', true), '')`).Scan(&role, &company); err != nil {
			t.Fatal(err)
		}
		if role == "kiflet_company" || company != "" {
			t.Fatalf("the connection was left as %s for company %q", role, company)
		}
	}

	// Reading.
	if n := number(p, our, loads); n != 1 {
		t.Errorf("a query without a company saw %d loads, want our 1", n)
	}
	owner()
	if n := number(p, our, loads+` WHERE tenant_id = $1`, them); n != 0 {
		t.Errorf("a query for another company saw %d of its loads", n)
	}
	if n := number(p, every, loads+` WHERE tenant_id = ANY($1)`, []pgtype.UUID{us, them}); n != 4 {
		t.Errorf("work for every company saw %d loads, want 4", n)
	}
	for _, name := range all[string](t, `SELECT relname::text FROM pg_class c WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p') AND NOT relispartition
		AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id')`) {
		if n := number(p, our, `SELECT count(*) FROM `+name+` WHERE tenant_id IS DISTINCT FROM $1`, us); n != 0 {
			t.Errorf("saw %d rows of %s that aren't ours", n, name)
		}
	}
	if n := number(p, our, `SELECT count(*) FROM tenants`); n != 1 {
		t.Errorf("saw %d companies", n)
	}
	rows, err := p.Query(our, `SELECT id::text FROM shipments`)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(ids, []string{mine}) {
		t.Errorf("our loads: %v %v", ids, err)
	}

	// Writing.
	for _, sql := range []string{`UPDATE shipments SET cargo_description = 'theirs' WHERE tenant_id = $1`, `DELETE FROM shipments WHERE tenant_id = $1`} {
		if tag, err := p.Exec(our, sql, them); err != nil || tag.RowsAffected() != 0 {
			t.Errorf("%s: %v %v", sql, tag, err)
		}
	}
	refused := func(what string, err error) {
		t.Helper()
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err = p.Exec(our, `INSERT INTO saved_filters (tenant_id, user_id, name, query) SELECT $1, id, 'x', 'y' FROM users LIMIT 1`, them)
	refused("a row given to another company", err)
	_, err = p.Exec(our, `UPDATE shipments SET tenant_id = $1`, them)
	refused("a load moved to another company", err)
	refused("the codes sent to phones", p.QueryRow(our, `SELECT count(*) FROM verification_codes`).Scan(new(int)))
	owner()

	// Nobody's work.
	if _, err := p.Exec(ctx, `-- name: Forgetful :exec
UPDATE shipments SET notes = ''`); !errors.Is(err, database.ErrNoCompany) || !strings.HasPrefix(err.Error(), "Forgetful: ") {
		t.Errorf("work for no one: %v", err)
	}
	if err := p.QueryRow(ctx, loads).Scan(new(int)); !errors.Is(err, database.ErrNoCompany) {
		t.Errorf("a row for no one: %v", err)
	}
	if _, err := p.Begin(ctx); !errors.Is(err, database.ErrNoCompany) {
		t.Errorf("a transaction for no one: %v", err)
	}

	// The errors callers know.
	if err := p.QueryRow(our, `SELECT 1 FROM shipments WHERE tenant_id = $1`, them).Scan(new(int)); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("no row: %v", err)
	}
	var pe *pgconn.PgError
	if err := p.QueryRow(our, `SELECT 1/count(*) FROM shipments WHERE tenant_id = $1`, them).Scan(new(int)); !errors.As(err, &pe) || pe.Code != "22012" {
		t.Errorf("a failing query: %v", err)
	}
	ended, end := context.WithCancel(our)
	end()
	if err := p.QueryRow(ended, loads).Scan(new(int)); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled query: %v", err)
	}
	owner()

	// Transactions.
	tx, err := p.BeginTx(our, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if n := number(tx, our, loads); n != 1 {
		t.Errorf("a transaction saw %d loads, want our 1", n)
	}
	if n := number(tx, every, loads+` WHERE tenant_id = $1`, them); n != 3 {
		t.Errorf("a query for every company, in ours: %d loads, want their 3", n)
	}
	if n := number(tx, ctx, loads); n != 1 {
		t.Errorf("back in our transaction: %d loads, want our 1", n)
	}
	// Whatever a transaction can do is confined, after a query that wasn't.
	number(tx, every, loads)
	batch := &pgx.Batch{}
	batch.Queue(loads)
	sent, n := tx.SendBatch(our, batch), 0
	if err := errors.Join(sent.QueryRow().Scan(&n), sent.Close()); err != nil || n != 1 {
		t.Errorf("a batch in a transaction saw %d loads, want our 1 (%v)", n, err)
	}
	if _, err := tx.Begin(our); err == nil {
		t.Error("a transaction within a transaction was let through")
	}
	var mode string
	if err := tx.QueryRow(our, `SELECT current_setting('transaction_isolation') || ', ' || current_setting('transaction_read_only')`).Scan(&mode); err != nil || mode != "repeatable read, on" {
		t.Errorf("the transaction is %q %v", mode, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	owner()

	tx, err = p.Begin(our)
	if err != nil {
		t.Fatal(err)
	}
	number(tx, every, loads)
	_, err = tx.CopyFrom(our, pgx.Identifier{"alert_rules"}, []string{"tenant_id"}, pgx.CopyFromRows([][]any{{them}}))
	if !errors.As(err, &pe) || pe.Code != "0A000" {
		t.Errorf("rows copied to another company: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	owner()
}
