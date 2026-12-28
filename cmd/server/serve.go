package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/app"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// shutdownGrace is how long a stopping server gives requests in progress
	// and the text or email being sent. Compose's stop_grace_period allows
	// for it.
	shutdownGrace = 30 * time.Second
	// tracesGrace is how long it then gives the last traces.
	tracesGrace = 3 * time.Second
)

// serve is `server serve`: it answers requests and does the background work
// of the process's roles until ctx ends.
func serve(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error {
	if err := rolesFlag(cfg, args); err != nil {
		return err
	}
	flush, err := tracing.Setup(ctx, cfg.Monitoring.TracesTo, "kiflet", cfg.Roles.String(), func(err error) {
		log.WarnContext(ctx, "traces lost: the collector isn't taking them", logger.Err(err))
	})
	if err != nil {
		return err
	}
	defer func() {
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), tracesGrace)
		defer cancel()
		if err := flush(last); err != nil {
			log.WarnContext(ctx, "the last traces are lost", logger.Err(err))
		}
	}()
	with := withPool
	if cfg.Database.AutoMigrate {
		with = withMigrated
	}
	return with(ctx, cfg, log, func(pool *pgxpool.Pool) error {
		a, err := app.New(cfg, pool, log, app.Options{})
		if err != nil {
			return err
		}
		defer a.Close()
		return runApp(ctx, a, cfg, log)
	})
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

// runApp runs the app until ctx ends, and stops it without losing anything.
func runApp(ctx context.Context, a *app.App, cfg *config.Config, log *slog.Logger) error {
	working, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	worked := make(chan struct{})
	go func() {
		a.Run(working)
		close(worked)
	}()

	leaving := &drain{next: a.Handler()}
	srv := newHTTPServer(cfg.HTTP.Port, leaving)
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return err
	}
	failed := make(chan error, 1)
	go func() {
		announce(ctx, a, cfg, log)
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) && !leaving.on.Load() {
			failed <- err
		}
		close(failed)
	}()

	select {
	case err := <-failed:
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
	grace, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	err = srv.Shutdown(grace)
	stopWork()
	select {
	case <-worked:
	case <-grace.Done():
		log.WarnContext(ctx, "stopped while still sending: what was being sent goes again within five minutes")
	}
	return err
}

func newHTTPServer(port string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + port,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		// A sync with photos on a slow link: longer than the driver app's own
		// three minutes, so the app gives up first and knows to try again.
		ReadTimeout:    4 * time.Minute,
		WriteTimeout:   4 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 1 << 16,
	}
}

// announce says where the server is, and which of its providers are
// stand-ins.
func announce(ctx context.Context, a *app.App, cfg *config.Config, log *slog.Logger) {
	texts, email := a.Services.SMS.ProviderName(), a.Services.Mail.ProviderName()
	log.InfoContext(ctx, "the server is running",
		slog.String("app", cfg.AppName), slog.String("addr", ":"+cfg.HTTP.Port), slog.String("url", cfg.PublicURL),
		slog.String("sms", texts), slog.String("email", email), slog.String("payments", cfg.Payments.Provider))
	var printed []string
	if texts == config.Mock {
		printed = append(printed, "SMS")
	}
	if email == config.Mock {
		printed = append(printed, "email")
	}
	if len(printed) > 0 {
		log.InfoContext(ctx, "stand-ins: what they would send is printed here",
			slog.String("for", strings.Join(printed, " and ")))
	}
	if cfg.Payments.Provider == config.Mock {
		log.InfoContext(ctx, "Payments are simulated: the providers' pages are pages of this server, "+
			"and no money moves")
	}
	if cfg.SandboxURL != "" {
		log.InfoContext(ctx, "The providers are the sandbox's: no text reaches a phone and no money moves",
			slog.String("sandbox", cfg.SandboxURL))
	}
}
