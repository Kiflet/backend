//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/kiflet/backend/migrations"
)

// TestMigrations (operations): the migrations build the schema, each can run
// a second time without changing it, and they come down to nothing and up
// again to the same schema. A database is migrated when the app starts, so a
// migration that half ran must be safe to run again. Each is run again
// before the next: a later one may drop what an earlier one reads.
func TestMigrations(t *testing.T) {
	ctx := context.Background()
	conn, db := scratchDatabase(t)

	files, err := fs.Glob(migrations.FS, "*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	slices.Sort(files)
	for _, name := range files {
		if err := goose.UpByOneContext(ctx, db, "."); err != nil {
			t.Fatalf("up to %s: %v", name, err)
		}
		once := schemaOf(t, conn)
		raw, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, upSection(string(raw))); err != nil {
			t.Fatalf("%s again: %v", name, err)
		}
		if after := schemaOf(t, conn); after != once {
			t.Fatalf("%s run again changed the schema:\n%s", name, schemaDiff(once, after))
		}
	}
	if err := goose.UpByOneContext(ctx, db, "."); !errors.Is(err, goose.ErrNoNextVersion) {
		t.Fatalf("a migration the test didn't run again: %v", err)
	}
	built := schemaOf(t, conn)
	if !strings.Contains(built, "table shipments") || !strings.Contains(built, "trigger CREATE TRIGGER audit_logs_append_only") {
		t.Fatalf("the migrations built something unexpected:\n%s", built)
	}

	if err := goose.DownToContext(ctx, db, ".", 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if left := schemaOf(t, conn); left != "" {
		t.Fatalf("the migrations' Down sections left:\n%s", left)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		t.Fatalf("up after down: %v", err)
	}
	if again := schemaOf(t, conn); again != built {
		t.Fatalf("up after down built a different schema:\n%s", schemaDiff(built, again))
	}
}

// scratchDatabase makes an empty database beside the tests' own, and
// removes it when the test ends.
func scratchDatabase(t *testing.T) (*pgx.Conn, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("kiflet_migrations_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	// Past PgBouncer, which knows only the tests' own database.
	u, err := url.Parse(directURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgx.ParseConfig(u.String())
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		db.Close()
		conn.Close(ctx)
		if _, err := pool.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Logf("removing %s: %v", name, err)
		}
	})
	return conn, db
}

// upSection is a migration file's Up statements, as one script.
func upSection(file string) string {
	_, up, _ := strings.Cut(file, "-- +goose Up")
	up, _, _ = strings.Cut(up, "-- +goose Down")
	var keep []string
	for _, line := range strings.Split(up, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "-- +goose") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

// schemaOf describes the schema the migrations made, one line per column,
// constraint, index, trigger, function and sequence, sorted. What belongs
// to an extension and goose's own table are left out. Columns are numbered
// in their order, which the generated code follows.
func schemaOf(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var s *string
	err := conn.QueryRow(context.Background(), `
WITH ours AS (
	SELECT c.oid, c.relname, c.relkind FROM pg_class c
	WHERE c.relnamespace = 'public'::regnamespace
	  AND c.relname NOT LIKE 'goose_db_version%'
	  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
)
SELECT string_agg(line, E'\n' ORDER BY line) FROM (
	SELECT 'table ' || relname AS line FROM ours WHERE relkind = 'r'
	UNION ALL
	SELECT format('column %s %s %s %s%s%s%s', o.relname,
		lpad((row_number() OVER (PARTITION BY a.attrelid ORDER BY a.attnum))::text, 3, '0'),
		a.attname, format_type(a.atttypid, a.atttypmod),
		CASE WHEN a.attnotnull THEN ' not null' ELSE '' END,
		COALESCE(' default ' || pg_get_expr(d.adbin, d.adrelid), ''),
		CASE WHEN a.attidentity <> '' THEN ' identity ' || a.attidentity::text ELSE '' END)
	FROM ours o JOIN pg_attribute a ON a.attrelid = o.oid
	LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
	WHERE o.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped
	UNION ALL
	SELECT format('constraint %s %s %s', o.relname, k.conname, pg_get_constraintdef(k.oid))
	FROM pg_constraint k JOIN ours o ON o.oid = k.conrelid
	UNION ALL
	SELECT 'index ' || pg_get_indexdef(i.indexrelid)
	FROM pg_index i JOIN ours o ON o.oid = i.indexrelid
	UNION ALL
	SELECT 'trigger ' || pg_get_triggerdef(g.oid)
	FROM pg_trigger g JOIN ours o ON o.oid = g.tgrelid WHERE NOT g.tgisinternal
	UNION ALL
	SELECT 'sequence ' || relname FROM ours WHERE relkind = 'S'
	UNION ALL
	SELECT 'function ' || pg_get_functiondef(p.oid) FROM pg_proc p
	WHERE p.pronamespace = 'public'::regnamespace
	  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
) lines`).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

// schemaDiff lists the lines only one of two schemas has.
func schemaDiff(a, b string) string {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for _, l := range la {
		if !slices.Contains(lb, l) {
			out = append(out, "- "+l)
		}
	}
	for _, l := range lb {
		if !slices.Contains(la, l) {
			out = append(out, "+ "+l)
		}
	}
	return strings.Join(out, "\n")
}

// TestSmallerPositionsKeepsTheRows (FR-019): positions stored before their
// table was made smaller are all there after, and after going back.
func TestSmallerPositionsKeepsTheRows(t *testing.T) {
	ctx := context.Background()
	conn, db := scratchDatabase(t)
	const before, smaller = 20261225000300, 20261225000400
	if err := goose.UpToContext(ctx, db, ".", before); err != nil {
		t.Fatal(err)
	}
	const known = "0d6f7a52-1f0e-4b0b-8d6e-2f1f3c1b7a90"
	if _, err := conn.Exec(ctx, `
WITH t AS (INSERT INTO tenants (name, slug, plan) VALUES ('Kept Freight', 'kept-freight', 'trial') RETURNING id),
u AS (INSERT INTO users (tenant_id, full_name, phone, role, password_hash) SELECT id, 'Kept Driver', '0911000001', 'driver', 'x' FROM t RETURNING id, tenant_id),
s AS (INSERT INTO shipments (tenant_id, tracking_number, driver_id, customer_name, customer_phone, origin_address, destination_address, status)
	SELECT tenant_id, 'KEPT-1', id, 'Customer', '0911000002', 'Addis Ababa', 'Adama', 'in_transit' FROM u RETURNING id, tenant_id, driver_id)
INSERT INTO tracking_events (tenant_id, shipment_id, driver_id, coordinates, accuracy_meters, speed_kph, battery_level, event_type, recorded_at, synced_at, device_id, client_id)
SELECT s.tenant_id, s.id, s.driver_id, ST_SetSRID(ST_MakePoint(38.75, 9 + n * 0.01), 4326), 12.5, 40, 80, 'gps_ping', NOW() - n * INTERVAL '1 day', NOW(), 'phone',
	CASE n WHEN 0 THEN '`+known+`' WHEN 1 THEN 'fix-1' END
FROM s, generate_series(0, 99) n`); err != nil {
		t.Fatal(err)
	}
	count := func(what, where string, want int) {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM tracking_events WHERE "+where).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d positions, want %d (%v)", what, n, want, err)
		}
	}
	if err := goose.UpToContext(ctx, db, ".", smaller); err != nil {
		t.Fatal(err)
	}
	count("after", "round(((latitude - 9) * 100)::numeric) BETWEEN 0 AND 99 AND longitude = 38.75 AND accuracy_meters = 12.5 AND speed_kph = 40 AND battery_level = 80", 100)
	count("the phone's own ID", "client_id = '"+known+"'", 1)
	count("a day each", "tableoid::regclass::text = 'tracking_events_p' || to_char(recorded_at AT TIME ZONE 'UTC', 'YYYYMMDD') AND recorded_at > NOW() - INTERVAL '89 days'", 89)
	if err := goose.DownToContext(ctx, db, ".", before); err != nil {
		t.Fatal(err)
	}
	count("back again", "round(((ST_Y(coordinates) - 9) * 100)::numeric) BETWEEN 0 AND 99 AND event_type = 'gps_ping'", 100)
}
