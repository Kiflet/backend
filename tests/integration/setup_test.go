//go:build integration

// Package integration drives the whole application — HTTP handlers, services
// and a real PostGIS database — the way browsers, the driver app and the SMS
// provider do.
//
// Set TEST_DATABASE_URL to use a running server (a scratch database is
// created on it and dropped afterwards); otherwise a PostGIS container is
// started with testcontainers.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kiflet/backend/internal/app"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/migrations"
	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/logger"
)

var pool *pgxpool.Pool

// everyone is the context of a test that calls a service itself, as the
// background work does: for no one company.
var everyone = database.ForEveryCompany(context.Background())

func TestMain(m *testing.M) {
	ctx := context.Background()
	dsn, cleanup, err := testDatabase(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "integration database:", err)
		os.Exit(1)
	}
	code := func() int {
		defer cleanup()
		directURL = dsn
		defer func() { stopPgBouncer() }()
		if throughPgBouncer() {
			if dsn, err = sharedPgBouncer(); err != nil {
				fmt.Fprintln(os.Stderr, "pgbouncer:", err)
				return 1
			}
		}
		if pool, err = pgxpool.New(ctx, dsn); err != nil {
			fmt.Fprintln(os.Stderr, "connect:", err)
			return 1
		}
		defer pool.Close()
		defer func() { stopObjectStore() }()
		defer func() { stopRabbitMQ() }()
		defer func() { stopRedis() }()
		if err := migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

// testDatabase returns a DSN for an empty database and a function that removes it.
func testDatabase(ctx context.Context) (string, func(), error) {
	if base := os.Getenv("TEST_DATABASE_URL"); base != "" {
		admin, err := pgx.Connect(ctx, base)
		if err != nil {
			return "", nil, err
		}
		name := fmt.Sprintf("kiflet_it_%d", time.Now().UnixNano())
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
			admin.Close(ctx)
			return "", nil, err
		}
		u, err := url.Parse(base)
		if err != nil {
			return "", nil, err
		}
		u.Path = "/" + name
		return u.String(), func() {
			if pool != nil {
				pool.Close()
			}
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			admin.Close(ctx)
		}, nil
	}

	c, err := postgres.Run(ctx, "postgis/postgis:17-3.6-alpine",
		postgres.WithDatabase("kiflet"), postgres.WithUsername("kiflet"), postgres.WithPassword("kiflet"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		return "", nil, err
	}
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return "", nil, err
	}
	return dsn, func() { _ = c.Terminate(ctx) }, nil
}

func migrate(ctx context.Context) error {
	direct, err := database.NewDirect(directURL, pool)
	if err != nil {
		return err
	}
	db := direct.DB()
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.UpContext(ctx, db, ".")
}

// The stand-in CBE Birr's merchant ID, and the login its servers use.
const (
	cbeMerchant = "100100"
	cbeUser     = "cbebirr"
	cbePassword = "integration-cbebirr-password"
)

// env is one running copy of the app.
type env struct {
	t     *testing.T
	srv   *httptest.Server
	app   *app.App
	stop  func() // stops the background workers, once they finish what they hold
	inbox *console.Console
	// texts, when set, are the texts a phone has received, for an app whose
	// texts go to phones other than the inbox's.
	texts func(phone string) []console.Item
	seen  map[string]time.Time // newest message received, by kind and recipient
	files string               // where uploaded images are stored
}

// setup is what a test can change before the app starts: its settings, and
// where its texts can be read. base is the app's address.
type setup struct {
	base  string
	cfg   *config.Config
	texts func(phone string) []console.Item
	// jobs runs the timed jobs on their schedule (withJobs).
	jobs bool
	// pool is what the app's queries go through: the tests' own, unless
	// changed.
	pool *pgxpool.Pool
}

// withJobs runs the timed jobs on their schedule, as the server does.
func withJobs(s *setup) { s.jobs = true }

// newEnv starts the app as the server command does, with the stand-in
// providers. They print what they would send to the inbox, which the tests
// read as a developer reads the terminal; with SMS a stand-in, the SMS
// webhooks take no secret, as in development. The periodic jobs run only
// when a test calls them, as every app shares the database.
func newEnv(t *testing.T, options ...func(*setup)) *env {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	base := "http://" + ts.Listener.Addr().String()
	tz, _ := time.LoadLocation("Africa/Addis_Ababa")
	cfg := &config.Config{
		PublicURL: base, AppName: "Kiflet", Timezone: tz, Environment: "test",
		Secret:             []byte("integration-test-secret-0123456789abcdef"),
		RetainShipmentDays: 365,
		HTTP:               config.HTTP{Port: "0"},
		Monitoring:         config.Monitoring{MetricsToken: metricsToken},
		Storage:            config.Storage{Type: "local", Path: t.TempDir()},
		SMS:                config.SMS{Provider: config.Mock, Number: "6060"},
		Mail:               config.Mail{Provider: config.Mock},
		Push:               config.Push{Provider: config.Mock},
		Payments: config.Payments{
			Provider: config.Mock, BankDetails: "Test Bank, account 123",
			CBEBirr: config.CBEBirr{MerchantID: cbeMerchant, CallbackUsername: cbeUser, CallbackPassword: cbePassword},
		},
		Support: config.Support{Email: "support@kiflet.test", Phone: "+251 11 000 0000", Telegram: "kiflet_support"},
	}
	s := &setup{base: base, cfg: cfg, pool: pool}
	if throughPgBouncer() {
		cfg.Database.DirectURL = directURL
	}
	// TEST_RABBITMQ=1 runs every test with its work on RabbitMQ, as
	// production runs.
	if os.Getenv("TEST_RABBITMQ") != "" {
		options = append([]func(*setup){withRabbitMQ(rabbitURL(t))}, options...)
	}
	for _, o := range options {
		o(s)
	}
	log := logger.Discard()
	if os.Getenv("TEST_LOG") != "" { // the server's log, to see why a request failed
		log = logger.New(logger.Options{Text: true, Output: os.Stderr})
	}
	inbox := console.New(nil, time.Now)
	a, err := app.New(cfg, s.pool, log, app.Options{Console: inbox, NoJobs: !s.jobs})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: ts, app: a, inbox: inbox, texts: s.texts, seen: map[string]time.Time{}, files: cfg.Storage.Path}
	if os.Getenv("TEST_RABBITMQ") != "" && e.texts == nil {
		// Any running app's worker may take a text from the shared queue,
		// as with one real provider: every running app's outbox is read.
		inboxes.add(inbox)
		t.Cleanup(func() { inboxes.remove(inbox) })
		e.texts = func(string) []console.Item { return inboxes.items() }
	}
	// Cleanups run last first: the server stops, then the workers finish
	// what they hold, before the next test starts.
	e.work()
	t.Cleanup(a.Close)
	t.Cleanup(func() { e.stop() })
	ts.Config.Handler = contract(t, a.Handler())
	ts.Start()
	t.Cleanup(ts.Close)
	return e
}

// job does one of the timed jobs now, whichever process has its turn.
func (e *env) job(ctx context.Context, name string) error {
	e.t.Helper()
	job, ok := e.app.Jobs.List.Find(name)
	if !ok {
		e.t.Fatalf("there is no job %q", name)
	}
	return job.Do(ctx)
}

// work starts the app's background workers, as the server does on start.
func (e *env) work() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.app.Run(ctx)
		close(done)
	}()
	e.stop = func() {
		cancel()
		<-done
	}
}

// received waits for an SMS or email to a recipient that mentions text and
// is newer than the last one this test received, and returns it.
func (e *env) received(kind, to, text string) console.Item {
	e.t.Helper()
	key := kind + " " + to
	deadline := time.Now().Add(5 * time.Second)
	for {
		items := e.inbox.Items()
		switch {
		case kind == "sms" && e.texts != nil:
			items = e.texts(to)
		case kind == "push" && os.Getenv("TEST_RABBITMQ") != "":
			items = inboxes.items() // any running app may have sent it
		}
		for _, it := range items {
			if it.Kind == kind && it.To == to && it.At.After(e.seen[key]) && strings.Contains(it.Title+"\n"+it.Body, text) {
				e.seen[key] = it.At
				return it
			}
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("no %s to %s mentioning %q", kind, to, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

var codeRe = regexp.MustCompile(`\b\d{6}\b`)

// code waits for an SMS with a one-time code and returns the code.
func (e *env) code(phone string) string {
	e.t.Helper()
	m := codeRe.FindString(e.received("sms", phone, "code").Body)
	if m == "" {
		e.t.Fatalf("no code in the SMS to %s", phone)
	}
	return m
}

// ---------------------------------------------------------------------------
// Browser sessions
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// The driver app
// ---------------------------------------------------------------------------

type driverApp struct {
	e      *env
	token  string
	device string
}

func (e *env) api(method, path, token string, body, out any) int {
	e.t.Helper()
	status, _ := e.apiWithHeaders(method, path, token, body, out)
	return status
}

// apiWithHeaders is api, with the answer's headers.
func (e *env) apiWithHeaders(method, path, token string, body, out any) (int, http.Header) {
	e.t.Helper()
	return e.apiSending(method, path, token, nil, body, out)
}

// apiSending is apiWithHeaders, sending these headers too.
func (e *env) apiSending(method, path, token string, headers map[string]string, body, out any) (int, http.Header) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return res.StatusCode, res.Header
}

// signIn signs a driver in on a new phone and sets their own PIN.
func (e *env) signIn(phone, tempPIN string) *driverApp {
	e.t.Helper()
	d := &driverApp{e: e, device: fmt.Sprintf("device-%d", rand.IntN(1e9))}
	var login struct {
		Token         string `json:"token"`
		MustChangePIN bool   `json:"must_change_pin"`
	}
	if code := e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": phone, "pin": tempPIN, "device_id": d.device}, &login); code != http.StatusOK {
		e.t.Fatalf("driver login: status %d", code)
	}
	if !login.MustChangePIN {
		e.t.Error("a new driver should have to choose their own PIN")
	}
	d.token = login.Token
	if code := e.api("POST", "/api/v1/driver/pin", d.token, map[string]string{"current_pin": tempPIN, "new_pin": "4826"}, nil); code != http.StatusOK {
		e.t.Fatalf("change PIN: status %d", code)
	}
	return d
}

func (d *driverApp) sync(req api.SyncRequest) (api.SyncResponse, int) {
	d.e.t.Helper()
	req.DeviceId = d.device
	var resp api.SyncResponse
	code := d.e.api("POST", "/api/v1/driver/sync", d.token, req, &resp)
	if os.Getenv("TEST_RABBITMQ") != "" && resp.LocationsStored > 0 {
		// Through RabbitMQ the positions are written a moment later: the
		// test goes on once they are, as it would without.
		var loads []string
		var lats, lngs []float64
		for _, l := range req.Locations {
			loads, lats, lngs = append(loads, l.ShipmentId), append(lats, l.Lat), append(lngs, l.Lng)
		}
		eventually(d.e.t, "the positions written by the tracking worker", func() bool {
			return scalar[int64](d.e.t, `SELECT count(*) FROM tracking_events
				WHERE shipment_id::text = ANY($1) AND (latitude, longitude) IN (SELECT unnest($2::float8[]), unnest($3::float8[]))`, loads, lats, lngs) >= int64(resp.LocationsStored)
		})
	}
	return resp, code
}

// inboxes are the outboxes of the apps running, for TEST_RABBITMQ.
var inboxes = &inboxSet{}

type inboxSet struct {
	mu  sync.Mutex
	all []*console.Console
}

func (s *inboxSet) add(c *console.Console) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = append(s.all, c)
}

func (s *inboxSet) remove(c *console.Console) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = slices.DeleteFunc(s.all, func(x *console.Console) bool { return x == c })
}

func (s *inboxSet) items() []console.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []console.Item
	for _, c := range s.all {
		out = append(out, c.Items()...)
	}
	return out
}

// status reports one status change made now and returns the server's
// verdict on it.
func (d *driverApp) status(clientID, shipmentID, status string) api.SyncResult {
	d.e.t.Helper()
	return d.statusAt(clientID, shipmentID, status, time.Now())
}

// statusAt reports a status change the driver made at a given time, as a
// phone sending its outbox after being offline does.
func (d *driverApp) statusAt(clientID, shipmentID, status string, at time.Time) api.SyncResult {
	d.e.t.Helper()
	resp, code := d.sync(api.SyncRequest{Statuses: []api.SyncStatus{{
		ClientId: clientID, ShipmentId: shipmentID, Status: status, RecordedAt: at,
	}}})
	if code != http.StatusOK || len(resp.Results) != 1 {
		d.e.t.Fatalf("sync %s: status %d, results %+v", status, code, resp.Results)
	}
	return resp.Results[0]
}

// pod sends a proof of delivery and returns the server's verdict on it.
func (d *driverApp) pod(p api.SyncPOD) api.SyncResult {
	d.e.t.Helper()
	if p.ClientId == "" {
		p.ClientId = clientID()
	}
	if p.Signature == "" {
		p.Signature = signaturePNG
	}
	if p.RecordedAt.IsZero() {
		p.RecordedAt = time.Now()
	}
	resp, code := d.sync(api.SyncRequest{Pods: []api.SyncPOD{p}})
	if code != http.StatusOK || len(resp.Results) != 1 {
		d.e.t.Fatalf("sync POD: status %d, results %+v", code, resp.Results)
	}
	return resp.Results[0]
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// phoneNumber is a number no other call returns: one belongs to one account
// only, and of the hundreds a run takes at random, two would now and then be
// the same.
func phoneNumber() string { return fmt.Sprintf("091%07d", (firstPhone+phones.Add(1))%1e7) }

var (
	firstPhone = rand.Int64N(1e7)
	phones     atomic.Int64
)

func clientID() string { return fmt.Sprintf("c-%d", rand.Int64()) }

// position stores where a load's driver was, some time ago, as a tracking
// worker does.
func (e *env) position(shipmentID string, lat, lng float64, ago time.Duration) {
	e.t.Helper()
	b := tracking.Batch{
		TenantID: scalar[uuid.UUID](e.t, `SELECT tenant_id FROM shipments WHERE id = $1`, shipmentID),
		DriverID: scalar[uuid.UUID](e.t, `SELECT driver_id FROM shipments WHERE id = $1`, shipmentID),
		Fixes: []tracking.Fix{{
			ClientID: clientID(), ShipmentID: scalar[uuid.UUID](e.t, `SELECT $1::uuid`, shipmentID),
			Lat: lat, Lng: lng, RecordedAt: time.Now().Add(-ago),
		}},
	}
	for _, err := range e.app.Positions.Store(everyone, []tracking.Batch{b}) {
		if err != nil {
			e.t.Fatal(err)
		}
	}
}

func scalar[T any](t *testing.T, sql string, args ...any) T {
	t.Helper()
	var v T
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

// signaturePNG is a valid 1×1 PNG as a data URL.
const signaturePNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// storedFiles lists every file under a storage directory.
func storedFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !de.IsDir() {
			out = append(out, strings.TrimPrefix(p, dir))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
