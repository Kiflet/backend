//go:build parity

package parity

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// before is the commit that the app is compared with: the last one before its Go code
// was rewritten, in December 2026. Move it on when the differences made on purpose
// since (compare.go) become many, or it can't run on the schema any more.
// PARITY_BASE names another.
const before = "0eb050b4fe5afa1d5208f53b38e9353d61113a07"

// address is where both apps think they are, so that the links they write
// are the same.
const address = "kiflet.test"

// app is one of the two, with its own copy of the data.
type app struct {
	name string // "old" or "new"
	url  string
	db   *pgxpool.Pool
}

// startApps builds the app as it was and as it is, seeds a database, copies
// it, and starts each app on its own copy. Only the web role runs: texts
// and email stay queued, for the tests to read codes and links from, and no
// timed job changes one copy and not yet the other.
func startApps(t *testing.T) (older, newer *app) {
	t.Helper()
	dir := t.TempDir()
	root := output(t, "", "git", "rev-parse", "--show-toplevel")
	older, newer = &app{name: "old"}, &app{name: "new"}

	was := filepath.Join(dir, "was")
	base := before
	if v := os.Getenv("PARITY_BASE"); v != "" {
		base = v
	}
	if err := os.Mkdir(was, 0o700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "was.tar")
	output(t, root, "git", "archive", "--output", archive, base)
	output(t, was, "tar", "-xf", archive)
	var built sync.WaitGroup
	for from, to := range map[string]string{was: "old", root: "new"} {
		built.Go(func() {
			if out, err := command(from, "go", "build", "-trimpath", "-o", filepath.Join(dir, to), "./cmd/server").CombinedOutput(); err != nil {
				t.Errorf("building the %s app: %v\n%s", to, err, out)
			}
		})
	}
	built.Wait()
	if t.Failed() {
		t.FailNow()
	}

	oldDB, newDB := databases(t)
	files := filepath.Join(dir, "files-old")
	seed := command(dir, filepath.Join(dir, "old"), "seed")
	seed.Env = settings(dir, oldDB, files, "0")
	if out, err := seed.CombinedOutput(); err != nil {
		t.Fatalf("seeding: %v\n%s", err, out)
	}
	alike(t, oldDB)
	copied := filepath.Join(dir, "files-new")
	if err := os.CopyFS(copied, os.DirFS(files)); err != nil {
		t.Fatal(err)
	}
	execute(t, "CREATE DATABASE "+databaseName(newDB)+" TEMPLATE "+databaseName(oldDB))
	older.start(t, dir, oldDB, files)
	newer.start(t, dir, newDB, copied)
	return older, newer
}

// alike has the database, and so its copy, answer in the same order where
// a query leaves it open. Rows stored at the same instant come by their IDs
// or in any order: so each table makes its IDs in a fixed order, and no two
// of its rows are of the same microsecond.
func alike(t *testing.T, db string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), `
		CREATE TABLE parity_made (name text PRIMARY KEY, n bigint NOT NULL);
		CREATE FUNCTION parity_next(of text) RETURNS bigint LANGUAGE sql SECURITY DEFINER AS $$
			INSERT INTO parity_made VALUES (of, 1) ON CONFLICT (name) DO UPDATE SET n = parity_made.n + 1 RETURNING n
		$$;
		CREATE FUNCTION parity_id(of text) RETURNS uuid LANGUAGE sql AS $$ SELECT md5(of || parity_next(of))::uuid $$;
		CREATE FUNCTION parity_apart() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			RETURN jsonb_populate_record(NEW, jsonb_build_object(TG_ARGV[0],
				(to_jsonb(NEW) ->> TG_ARGV[0])::timestamptz + parity_next(TG_TABLE_NAME || TG_ARGV[0]) * interval '1 microsecond'));
		END $$;
		SET session_replication_role = replica; -- history refuses changes
		DO $$ DECLARE c record; BEGIN
			FOR c IN SELECT table_name AS t, column_name AS name, column_default AS made FROM information_schema.columns
				JOIN pg_class ON oid = format('public.%I', table_name)::regclass
				WHERE table_schema = 'public' AND relkind = 'r' AND NOT relispartition LOOP
				IF c.made = 'gen_random_uuid()' THEN
					EXECUTE format('ALTER TABLE %I ALTER COLUMN %I SET DEFAULT parity_id(%L)', c.t, c.name, c.t);
				ELSIF c.name IN ('created_at', 'occurred_at', 'recorded_at') THEN
					EXECUTE format('UPDATE %1$I SET %2$I = %2$I + parity_next(%3$L) * interval %4$L', c.t, c.name, c.t || c.name, '1 microsecond');
					EXECUTE format('CREATE TRIGGER parity_%2$s BEFORE INSERT ON %1$I FOR EACH ROW EXECUTE FUNCTION parity_apart(%2$L)', c.t, c.name);
				END IF;
			END LOOP;
		END $$`); err != nil {
		t.Fatal(err)
	}
}

// settings is the environment both apps run in, and nothing of the
// developer's own.
func settings(dir, db, files, port string) []string {
	return []string{
		"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "PORT=" + port, "DATABASE_URL=" + db, "PUBLIC_URL=http://" + address,
		"APP_SECRET_FILE=" + filepath.Join(dir, "secret"), "STORAGE_PATH=" + files, "LOG_LEVEL=warn",
		// Each request comes from an address of its own, so that no limit
		// answers in the place of what is compared.
		"TRUST_PROXY=true",
		"SMS_INBOUND_SECRET=inbound-secret", "SMS_NUMBER=8080", "SUPPORT_EMAIL=help@kiflet.test",
	}
}

func (a *app) start(t *testing.T, dir, db, files string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	a.url = "http://127.0.0.1:" + port
	if a.db, err = pgxpool.New(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	var log bytes.Buffer
	cmd := exec.CommandContext(ctx, filepath.Join(dir, a.name), "serve", "--roles=web")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, settings(dir, db, files, port), &log, &log
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 20 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.db.Close()
		stop()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("the %s app's log:\n%s", a.name, tail(log.String(), 4000))
		}
	})
	for range 150 {
		res, err := http.Get(a.url + "/readyz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the %s app isn't ready", a.name)
}

// databases names two databases on TEST_DATABASE_URL's server, the first
// empty and the second to be made from it. Both go when the test ends.
func databases(t *testing.T) (first, second string) {
	t.Helper()
	u, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil || u.Host == "" {
		t.Fatal("TEST_DATABASE_URL names no Postgres: run make parity")
	}
	name := fmt.Sprintf("kiflet_parity_%d", time.Now().UnixNano())
	made := func(suffix string) string {
		of := *u
		of.Path = "/" + name + suffix
		t.Cleanup(func() { execute(t, "DROP DATABASE IF EXISTS "+name+suffix+" WITH (FORCE)") })
		return of.String()
	}
	first, second = made("_old"), made("_new")
	execute(t, "CREATE DATABASE "+databaseName(first))
	return first, second
}

func databaseName(dsn string) string {
	u, _ := url.Parse(dsn)
	return strings.TrimPrefix(u.Path, "/")
}

// execute runs a statement on the server's own database.
func execute(t *testing.T, sql string) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	conn, err := pgx.Connect(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func command(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...) //nolint:gosec // the test's own words
	cmd.Dir = dir
	return cmd
}

func output(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	out, err := command(dir, name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func tail(s string, n int) string { return s[max(0, len(s)-n):] }

// row is the first row of a query on the app's own database, as text.
func (a *app) row(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var v string
	if err := a.db.QueryRow(t.Context(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("the %s app's database: %s %v: %v", a.name, sql, args, err)
	}
	return v
}

var (
	codeRe = regexp.MustCompile(`\b\d{6}\b`)
	linkRe = regexp.MustCompile(`https?://\S+/([A-Za-z0-9_-]{20,})`)
)

// code is the latest code texted to a phone, waiting to be sent.
func (a *app) code(t *testing.T, phone string) string {
	t.Helper()
	return codeRe.FindString(a.row(t, `SELECT body FROM sms_messages WHERE phone = $1 AND body ~ '\m\d{6}\M' ORDER BY created_at DESC LIMIT 1`, phone))
}

// link is the end of the latest link sent to a phone or an email address.
func (a *app) link(t *testing.T, to string) string {
	t.Helper()
	m := linkRe.FindStringSubmatch(a.row(t, `SELECT body FROM (
		SELECT body, created_at FROM sms_messages WHERE phone = $1 UNION ALL SELECT body, created_at FROM emails WHERE to_address = $1
	) sent WHERE body ~ '/(c|reset|verify-email)/' ORDER BY created_at DESC LIMIT 1`, to))
	if m == nil {
		t.Fatalf("the %s app sent no link to %s", a.name, to)
	}
	return m[1]
}

// answer is what an app said to a request.
type answer struct {
	status int
	header http.Header
	body   []byte
}

var client = &http.Client{
	Timeout:       30 * time.Second,
	Transport:     &http.Transport{MaxIdleConnsPerHost: 32},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// request is one request, to be sent to both apps.
type request struct {
	method, path string
	body         []byte
	header       map[string]string
}

func (a *app) send(r request) (answer, error) {
	req, err := http.NewRequestWithContext(context.Background(), r.method, a.url+r.path, bytes.NewReader(r.body))
	if err != nil {
		return answer{}, err
	}
	req.Host = address
	req.Header.Set("Origin", "http://"+address)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept-Encoding", "identity")
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return answer{status: res.StatusCode, header: res.Header, body: body}, err
}
