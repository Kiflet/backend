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
	"github.com/rs/zerolog"

	"github.com/kiflet/backend/internal/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/migrations"
	"github.com/kiflet/backend/pkg/tracing"
)

// alone are the commands that need none of the app's settings, and run before
// they are read.
var alone = map[string]func(context.Context, zerolog.Logger) error{
	"setup-storage": setupStorage,
	"backup-files": func(ctx context.Context, _ zerolog.Logger) error {
		return backupFiles(ctx, os.Args[2:], os.Stdout)
	},
	"restore-files": func(ctx context.Context, _ zerolog.Logger) error {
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
		log := zerolog.New(os.Stdout).With().Timestamp().Str("component", cmd).Logger()
		if err := run(ctx, log); err != nil {
			log.Error().Err(err).Msg("exiting")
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
				log.Info().Msg("demo data already loaded; left as it is")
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
		log.Error().Err(err).Msg("exiting")
		os.Exit(1)
	}
}

func newLogger(cfg *config.Config) zerolog.Logger {
	level, err := zerolog.ParseLevel(cfg.LogLevel)
	if err != nil || cfg.LogLevel == "" {
		level = zerolog.InfoLevel
	}
	var log zerolog.Logger
	if cfg.IsProduction() {
		log = zerolog.New(os.Stdout)
	} else {
		log = zerolog.New(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: "15:04:05"})
	}
	return log.Level(level).With().Timestamp().Logger()
}

// connect opens the database pool, waiting for the database to come up so
// the app and database can start together.
func connect(ctx context.Context, cfg *config.Config, log zerolog.Logger) (*pgxpool.Pool, error) {
	pc, err := database.PoolConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	pc.MaxConns = int32(cfg.DatabaseConns) //nolint:gosec // G115: 5 to 1000 (config)
	pc.MaxConnIdleTime = 5 * time.Minute
	if cfg.TracesTo != "" {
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
		log.Warn().Err(err).Msg("database not ready, retrying")
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func withPool(ctx context.Context, cfg *config.Config, log zerolog.Logger, fn func(*pgxpool.Pool) error) error {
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
func migrate(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log zerolog.Logger) error {
	direct, err := database.NewDirect(cfg.DatabaseDirectURL, pool)
	if err != nil {
		return err
	}
	lock, err := direct.Open(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer lock.Close(context.WithoutCancel(ctx)) //nolint:errcheck // closing, which frees the lock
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
		log.Info().Int64("from", before).Int64("to", after).Msg("database migrated")
	}
	return nil
}

// shutdownGrace is how long a stopping server gives requests in progress
// and the text or email being sent. Compose's stop_grace_period allows for it.
const shutdownGrace = 30 * time.Second

func serve(ctx context.Context, cfg *config.Config, log zerolog.Logger) error {
	traced, err := tracing.Setup(ctx, cfg.TracesTo, "kiflet", cfg.Roles.String(), func(err error) {
		log.Warn().Err(err).Msg("traces lost: the collector isn't taking them")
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
	if cfg.AutoMigrate {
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
		Addr:              ":" + cfg.Port,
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
		log.Info().Str("addr", httpSrv.Addr).Str("url", cfg.PublicURL).Str("sms", svc.SMS.ProviderName()).
			Str("email", svc.Mail.ProviderName()).Str("payments", cfg.PaymentProvider).Msg(cfg.AppName + " is running")
		var printed []string
		if svc.SMS.ProviderName() == "mock" {
			printed = append(printed, "SMS")
		}
		if svc.Mail.ProviderName() == "mock" {
			printed = append(printed, "email")
		}
		if len(printed) > 0 {
			log.Info().Msgf("Stand-ins for %s: what they would send is printed here", strings.Join(printed, " and "))
		}
		if cfg.PaymentProvider == "mock" {
			log.Info().Msg("Payments are simulated: the providers' pages are pages of this server, and no money moves")
		}
		if cfg.SandboxURL != "" {
			log.Info().Str("sandbox", cfg.SandboxURL).Msg("The providers are the sandbox's: no text reaches a phone and no money moves")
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
	log.Info().Msg("shutting down")
	if cfg.TrustProxy && cfg.Roles.Has("web") {
		leaving.start(listener)
	}
	done, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	err = httpSrv.Shutdown(done)
	stopBG()
	select {
	case <-worked:
	case <-done.Done():
		log.Warn().Msg("stopped while still sending: what was being sent goes again within five minutes")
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
