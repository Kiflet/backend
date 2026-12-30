//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/jobs"
)

// pgbouncerImage is the version deployments/ runs.
const pgbouncerImage = "edoburu/pgbouncer:v1.26.2-p0"

// directURL is the test database's own address, whatever pool goes through.
var directURL string

// sharedPgBouncer starts one PgBouncer in front of the test database, with
// production's configuration, for the tests that need one; TestMain stops
// it. It returns the database's address through it.
var sharedPgBouncer = sync.OnceValues(startPgBouncer)

var stopPgBouncer = func() {}

func startPgBouncer() (string, error) {
	ctx := context.Background()
	u, err := url.Parse(directURL)
	if err != nil {
		return "", err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return "", fmt.Errorf("the test database's port: %w", err)
	}
	password, _ := u.User.Password()
	const config = "../../deployments/pgbouncer/"
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:      pgbouncerImage,
			Entrypoint: []string{"/etc/pgbouncer/start.sh"},
			Env: map[string]string{
				"DB_HOST": testcontainers.HostInternal, "DB_PORT": u.Port(), "DB_NAME": u.Path[1:],
				"DB_USER": u.User.Username(), "DB_PASSWORD": password,
				// Fewer than the tests ask for at once, so that a
				// connection serves many clients.
				"POOL_SIZE": "8",
			},
			Files: []testcontainers.ContainerFile{
				{HostFilePath: config + "pgbouncer.ini", ContainerFilePath: "/etc/pgbouncer/pgbouncer.ini", FileMode: 0o644},
				{HostFilePath: config + "start.sh", ContainerFilePath: "/etc/pgbouncer/start.sh", FileMode: 0o755},
			},
			Tmpfs:           map[string]string{"/run/pgbouncer": "uid=70,gid=70,mode=0700"},
			HostAccessPorts: []int{port},
			ExposedPorts:    []string{"6432/tcp"},
			WaitingFor:      wait.ForLog("process up").WithStartupTimeout(time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return "", err
	}
	stopPgBouncer = func() { _ = c.Terminate(ctx, testcontainers.StopTimeout(time.Second)) }
	endpoint, err := c.PortEndpoint(ctx, "6432/tcp", "")
	if err != nil {
		return "", err
	}
	u.Host = endpoint
	return u.String(), nil
}

// bouncerPool is a pool that goes through PgBouncer.
func bouncerPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	address, err := sharedPgBouncer()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pgxpool.New(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// TestDirectAddressIsPostgres (operations): the address for locks and
// LISTEN is refused when it leads to PgBouncer, where two processes could
// hold one lock with no error.
func TestDirectAddressIsPostgres(t *testing.T) {
	ctx, bounced := context.Background(), bouncerPool(t)
	through, err := database.NewDirect("", bounced)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := through.Open(ctx); !errors.Is(err, database.ErrPooled) {
		t.Errorf("opened through PgBouncer: %v", err)
	}
	direct, err := database.NewDirect(directURL, bounced)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := direct.Open(ctx)
	if err != nil {
		t.Fatalf("Postgres itself: %v", err)
	}
	conn.Close(ctx)
}

// TestOneSchedulerLeadsBehindPgBouncer (operations): with the app's
// queries going through PgBouncer, one scheduler of two names the jobs,
// and when it stops the other takes over.
func TestOneSchedulerLeadsBehindPgBouncer(t *testing.T) {
	// Every job is due, whatever the tests before this one ran.
	if _, err := pool.Exec(context.Background(), `UPDATE job_runs SET started_at = started_at - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	through := func(s *setup) { s.pool, s.cfg.Database.DirectURL = bouncerPool(t), directURL }
	var named [2]atomic.Int32
	var stop [2]context.CancelFunc
	for i := range named {
		e := newEnv(t, through)
		ctx, cancel := context.WithCancel(everyone)
		stop[i] = cancel
		var done sync.WaitGroup
		done.Go(func() {
			e.app.Jobs.Schedule(ctx, func(context.Context, jobs.Job) error {
				named[i].Add(1)
				return nil
			})
		})
		t.Cleanup(func() { cancel(); done.Wait() })
	}
	leads := func(i int) bool { return named[i].Load() > 0 }
	within(t, 5*time.Second, "a scheduler leads", func() bool { return leads(0) || leads(1) })
	// Time enough for the other to have led too, if it could.
	time.Sleep(500 * time.Millisecond)
	if leads(0) && leads(1) {
		t.Fatal("both schedulers lead")
	}
	leader, other := 0, 1
	if leads(1) {
		leader, other = 1, 0
	}
	stop[leader]()
	// It asks for the lock every ten seconds.
	within(t, 15*time.Second, "the other takes over", func() bool { return leads(other) })
}

// TestManyClientsShareFewConnections (operations): prepared statements
// follow their client from one connection to the next, and a setting made
// for one transaction never reaches another.
func TestManyClientsShareFewConnections(t *testing.T) {
	ctx, bounced := context.Background(), bouncerPool(t)
	config := bounced.Config()
	config.MaxConns = 40
	many, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer many.Close()
	var clients sync.WaitGroup
	for client := range 40 {
		clients.Go(func() {
			for round := range 25 {
				tx, err := many.Begin(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				var before, got string
				// Several statements, each prepared once by each client.
				err = tx.QueryRow(ctx, "SELECT coalesce(current_setting('kiflet.purge', true), '')").Scan(&before)
				if err == nil {
					err = tx.QueryRow(ctx, "SELECT set_config('kiflet.purge', $1, true)", fmt.Sprint(client)).Scan(&got)
				}
				var sum int
				if err == nil {
					err = tx.QueryRow(ctx, fmt.Sprintf("SELECT $1::int + %d", round%5), client).Scan(&sum)
				}
				if cerr := tx.Commit(ctx); err == nil {
					err = cerr
				}
				if err != nil || before != "" || got != fmt.Sprint(client) || sum != client+round%5 {
					t.Errorf("client %d: before %q, got %q, sum %d: %v", client, before, got, sum, err)
					return
				}
			}
		})
	}
	clients.Wait()
}

// throughPgBouncer says every test goes through PgBouncer
// (TEST_PGBOUNCER=1), as production runs with it.
func throughPgBouncer() bool { return os.Getenv("TEST_PGBOUNCER") != "" }
