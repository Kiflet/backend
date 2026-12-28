package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/filebackup"
)

// restoreFiles is `restore-files [--check] --identity=<file> <list>`. With
// --check it reads all it would put back, and changes nothing.
func restoreFiles(ctx context.Context, _ *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("restore-files", flag.ContinueOnError)
	check := fs.Bool("check", false, "change nothing")
	identity := fs.String("identity", "", "the file of the private key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: restore-files [--check] [--identity=<file>] <kiflet_…_objects.list.gz[.age]>")
	}
	store, err := backupStore()
	if err != nil {
		return err
	}
	r := filebackup.Restore{Store: store, List: fs.Arg(0)}
	if *identity != "" {
		f, err := os.Open(*identity)
		if err != nil {
			return err
		}
		defer f.Close() //nolint:errcheck // only read
		if r.Identities, err = age.ParseIdentities(f); err != nil {
			return fmt.Errorf("the private key: %w", err)
		}
	}
	if *check {
		would, err := r.Check(ctx)
		if err == nil {
			fmt.Printf("%d files in the backup: %d to put back, and %d to delete that it doesn't have\n",
				would.Files, would.Put, would.Gone)
		}
		return err
	}
	done, err := r.Run(ctx)
	if err == nil {
		fmt.Printf("%d files in the backup: %d put back, and %d deleted that it doesn't have\n",
			done.Files, done.Put, done.Gone)
	}
	return err
}
