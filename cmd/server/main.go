// Command server runs Kiflet: the dispatcher dashboard, public tracking, the
// driver app and its API, and the background jobs, in one process.
//
//	server                      serve (the default)
//	server serve --roles=a,b    serve only some roles: web, worker,
//	                            scheduler, relay (ROLES; all by default)
//	server migrate              apply database migrations and exit
//	server seed                 load demo data into an empty database
//	server sms-in <phone> <text>  text the running server, as a phone would
//	server parked               count the messages RabbitMQ has parked, or
//	                            put a queue's back: parked retry <queue>
//	server setup-storage        make Garage ready for the app, and exit
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/kiflet/backend/internal/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/migrations"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/tracing"
)

// alone are the commands that need none of the app's settings, and run before
// they are read.
var alone = map[string]func(context.Context, *slog.Logger) error{
	"setup-storage": setupStorage,
	"backup-files": func(ctx context.Context, _ *slog.Logger) error {
		return backupFiles(ctx, os.Args[2:], os.Stdout)
	},
	"restore-files": func(ctx context.Context, _ *slog.Logger) error {
		return restoreFiles(ctx, os.Args[2:], os.Stdout)
	},
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if run, ok := alone[cmd]; ok {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		log := logger.New(logger.Options{Output: os.Stdout}).With(slog.String("component", cmd))
		if err := run(ctx, log); err != nil {
			log.ErrorContext(ctx, "exiting", logger.Err(err))
			stop()
			os.Exit(1) //nolint:gocritic // stop ran above
		}
		return
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration:", err)
		os.Exit(1)
	}
	log := newLogger(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "serve":
		if err = rolesFlag(cfg, os.Args[2:]); err == nil {
			err = serve(ctx, cfg, log)
		}
	case "migrate":
		err = withPool(ctx, cfg, log, func(pool *pgxpool.Pool) error { return migrate(ctx, cfg, pool, log) })
	case "seed":
		err = withPool(ctx, cfg, log, func(pool *pgxpool.Pool) error {
			if err := migrate(ctx, cfg, pool, log); err != nil {
				return err
			}
			err := seed(database.ForEveryCompany(ctx), cfg, pool, log)
			// --if-empty: a database already seeded is left as it is, so a
			// stack that seeds on start can be started again.
			if errors.Is(err, errSeeded) && slices.Contains(os.Args[2:], "--if-empty") {
				log.InfoContext(ctx, "demo data already loaded; left as it is")
				return nil
			}
			return err
		})
	case "seed-load":
		err = withPool(ctx, cfg, log, func(pool *pgxpool.Pool) error {
			if err := migrate(ctx, cfg, pool, log); err != nil {
				return err
			}
			return seedLoad(database.ForEveryCompany(ctx), cfg, pool, log, os.Args[2:])
		})
	case "parked":
		err = parked(ctx, cfg, log, os.Args[2:], os.Stdout)
	case "sms-in":
		err = smsIn(ctx, cfg, os.Args[2:])
	case "help", "-h", "--help":
		fmt.Println("usage: server [serve [--roles=web,worker,scheduler,relay] | migrate | seed [--if-empty] | seed-load --on=<host> [--companies=60 --drivers=200 --out=-] | sms-in <phone> <text> | parked [retry <queue>] | setup-storage | backup-files … | restore-files …]")
		return
	default:
		err = fmt.Errorf("unknown command %q (want serve, migrate, seed, seed-load, sms-in, parked, setup-storage, backup-files or restore-files)", cmd)
	}
	if err != nil {
		log.ErrorContext(ctx, "exiting", logger.Err(err))
		os.Exit(1)
	}
}

func newLogger(cfg *config.Config) *slog.Logger {
	return logger.New(logger.Options{
		Level: logger.Level(cfg.Monitoring.LogLevel), Text: !cfg.IsProduction(), Output: os.Stdout, TraceID: tracing.ID,
	})
}

// connect opens the database pool, waiting for the database to come up so
// the app and database can start together.
func connect(ctx context.Context, cfg *config.Config, log *slog.Logger) (*pgxpool.Pool, error) {
	pc, err := database.PoolConfig(cfg.Database.URL)
	if err != nil {
		return nil, err
	}
	pc.MaxConns = int32(cfg.Database.MaxConns) // 5 to 1000 (config)
	pc.MaxConnIdleTime = 5 * time.Minute
	if cfg.Monitoring.TracesTo != "" {
		pc.ConnConfig.Tracer = tracing.Postgres{}
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		pool, err := pgxpool.NewWithConfig(ctx, pc)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				return pool, nil
			}
			pool.Close()
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("connect to database: %w", err)
		}
		log.WarnContext(ctx, "database not ready, retrying", logger.Err(err))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func withPool(ctx context.Context, cfg *config.Config, log *slog.Logger, fn func(*pgxpool.Pool) error) error {
	pool, err := connect(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	return fn(pool)
}

// migrateLockKey is the advisory lock instances starting together take in
// turn, so that only the first applies the migrations. Arbitrary, and
// unlike the jobs' key.
const migrateLockKey = 7_311_043

// migrate applies what is pending, past PgBouncer: the lock is a session's,
// and so may be what a migration sets.
func migrate(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	direct, err := database.NewDirect(cfg.Database.DirectURL, pool)
	if err != nil {
		return err
	}
	lock, err := direct.Open(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer lock.Close(context.WithoutCancel(ctx)) // closing, which frees the lock
	if _, err := lock.Exec(ctx, "SELECT pg_advisory_lock($1)", migrateLockKey); err != nil {
		return fmt.Errorf("migrate: wait for another instance: %w", err)
	}

	db := direct.DB()
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	before, _ := goose.GetDBVersionContext(ctx, db)
	if err := goose.UpContext(ctx, db, "."); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	after, _ := goose.GetDBVersionContext(ctx, db)
	if after != before {
		log.InfoContext(ctx, "database migrated", slog.Int64("from", before), slog.Int64("to", after))
	}
	return nil
}

// shutdownGrace is how long a stopping server gives requests in progress
// and the text or email being sent. Compose's stop_grace_period allows for it.
const shutdownGrace = 30 * time.Second

func serve(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	traced, err := tracing.Setup(ctx, cfg.Monitoring.TracesTo, "kiflet", cfg.Roles.String(), func(err error) {
		log.WarnContext(ctx, "traces lost: the collector isn't taking them", logger.Err(err))
	})
	if err != nil {
		return err
	}
	defer func() {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = traced(last)
	}()
	pool, err := connect(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	if cfg.Database.AutoMigrate {
		if err := migrate(ctx, cfg, pool, log); err != nil {
			return err
		}
	}

	a, err := app.New(cfg, pool, log, app.Options{})
	if err != nil {
		return err
	}
	defer a.Close()
	svc := a.Services
	bg, stopBG := context.WithCancel(context.Background())
	defer stopBG()
	worked := make(chan struct{})
	go func() {
		a.Run(bg)
		close(worked)
	}()

	leaving := &drain{next: a.Handler()}
	httpSrv := &http.Server{
		Addr:              ":" + cfg.HTTP.Port,
		Handler:           leaving,
		ReadHeaderTimeout: 10 * time.Second,
		// A sync with photos on a slow link: longer than the driver app's own
		// three minutes, so the app gives up first and knows to try again.
		ReadTimeout:    4 * time.Minute,
		WriteTimeout:   4 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 1 << 16,
	}
	listener, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() {
		log.InfoContext(ctx, "the server is running",
			slog.String("app", cfg.AppName), slog.String("addr", httpSrv.Addr), slog.String("url", cfg.PublicURL),
			slog.String("sms", svc.SMS.ProviderName()), slog.String("email", svc.Mail.ProviderName()),
			slog.String("payments", cfg.Payments.Provider))
		var printed []string
		if svc.SMS.ProviderName() == "mock" {
			printed = append(printed, "SMS")
		}
		if svc.Mail.ProviderName() == "mock" {
			printed = append(printed, "email")
		}
		if len(printed) > 0 {
			log.InfoContext(ctx, "stand-ins: what they would send is printed here", slog.String("for", strings.Join(printed, " and ")))
		}
		if cfg.Payments.Provider == config.Mock {
			log.InfoContext(ctx, "Payments are simulated: the providers' pages are pages of this server, and no money moves")
		}
		if cfg.SandboxURL != "" {
			log.InfoContext(ctx, "The providers are the sandbox's: no text reaches a phone and no money moves",
				slog.String("sandbox", cfg.SandboxURL))
		}
		if err := httpSrv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) && !leaving.on.Load() {
			errc <- err
		}
		close(errc)
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Requests in progress finish first, so whatever they queue is in the
	// outbox. Then the workers finish the message in hand and hand back the
	// rest, which the next start sends.
	log.InfoContext(ctx, "shutting down")
	if cfg.HTTP.TrustProxy && cfg.Roles.Has("web") {
		leaving.start(listener)
	}
	done, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	err = httpSrv.Shutdown(done)
	stopBG()
	select {
	case <-worked:
	case <-done.Done():
		log.WarnContext(ctx, "stopped while still sending: what was being sent goes again within five minutes")
	}
	return err
}

// rolesFlag reads serve's --roles, which takes the place of ROLES.
func rolesFlag(cfg *config.Config, args []string) error {
	for i := 0; i < len(args); i++ {
		v, ok := strings.CutPrefix(args[i], "--roles=")
		if !ok && args[i] == "--roles" && i+1 < len(args) {
			v, ok = args[i+1], true
			i++
		}
		if !ok {
			return fmt.Errorf("serve: unknown argument %q (want --roles=web,worker,scheduler,relay)", args[i])
		}
		roles, err := config.ParseRoles(v)
		if err != nil {
			return err
		}
		cfg.Roles = roles
	}
	return nil
}
