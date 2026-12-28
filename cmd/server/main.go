// Command server runs Kiflet: the API of the web app, the public pages and
// the driver app, live updates, and the background jobs, in one process or
// several.
//
//	server                      serve (the default)
//	server serve --roles=a,b    serve only some roles: web, worker,
//	                            scheduler, relay (ROLES; all by default)
//	server migrate              apply database migrations and exit
//	server seed                 load demo data into an empty database
//	server seed-load            load a load test's companies and drivers
//	server sms-in <phone> <text>  text the running server, as a phone would
//	server parked               count the messages RabbitMQ has parked, or
//	                            put a queue's back: parked retry <queue>
//	server setup-storage        make Garage ready for the app, and exit
//	server backup-files         copy the app's files to a backup
//	server restore-files        put a backup's files back
//
// Each command has a file of its own.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/tracing"
)

// alone are the commands that need none of the app's settings, and run
// without reading them.
var alone = map[string]func(ctx context.Context, log *slog.Logger, args []string) error{
	"setup-storage": setupStorage,
	"backup-files":  backupFiles,
	"restore-files": restoreFiles,
}

// commands are the others.
var commands = map[string]func(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string) error{
	"serve":     serve,
	"migrate":   migrateOnly,
	"seed":      seedDemo,
	"seed-load": seedLoad,
	"parked":    parked,
	"sms-in":    smsIn,
	"help":      help,
	"-h":        help,
	"--help":    help,
}

func main() { os.Exit(run(os.Args[1:])) }

// run runs the command args name, and returns the process's exit code.
func run(args []string) int {
	name := "serve"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var log *slog.Logger
	var err error
	if command, ok := alone[name]; ok {
		log = logger.New(logger.Options{Output: os.Stdout}).With(slog.String("component", name))
		err = command(ctx, log, args)
	} else {
		var cfg *config.Config
		if cfg, err = config.Load(); err != nil {
			fmt.Fprintln(os.Stderr, "configuration:", err)
			return 1
		}
		log = logger.New(logger.Options{
			Level: logger.Level(cfg.Monitoring.LogLevel), Text: !cfg.IsProduction(),
			Output: os.Stdout, TraceID: tracing.ID,
		})
		if command, ok := commands[name]; ok {
			err = command(ctx, cfg, log, args)
		} else {
			err = fmt.Errorf("unknown command %q (want serve, migrate, seed, seed-load, sms-in, parked, "+
				"setup-storage, backup-files or restore-files)", name)
		}
	}
	if err != nil {
		log.ErrorContext(ctx, "exiting", logger.Err(err))
		return 1
	}
	return 0
}

func help(context.Context, *config.Config, *slog.Logger, []string) error {
	fmt.Println("usage: server [serve [--roles=web,worker,scheduler,relay] | migrate | seed [--if-empty] | " +
		"seed-load --on=<host> [--companies=60 --drivers=200 --out=-] | sms-in <phone> <text> | " +
		"parked [retry <queue>] | setup-storage | backup-files … | restore-files …]")
	return nil
}
