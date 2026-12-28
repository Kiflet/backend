package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kiflet/backend/pkg/filebackup"
	"github.com/kiflet/backend/pkg/storage"
)

// backupFiles and restoreFiles copy the app's bucket to a backup and back
// (pkg/filebackup). scripts/backup.sh and restore.sh run them in a container
// of the app's image (deployments/docker-compose.backup.yml), with the
// bucket's settings as STORE_S3_*, and not with the app's own settings.

// backupFiles is
//
//	backup-files --dir=<folder> --time=<time> [--kept=<file> --gone=<file> --expired=<file> --keep-days=<days>]
//
// kept names what is under objects/ already, wherever the backups are kept, a
// file a line. gone is what it wrote the last time, rewritten: which of those
// the app has no more, and since when. What no backup has any more, when each
// is kept for keep-days, it names in expired, for the caller to delete once
// the backup is safe. It encrypts to BACKUP_AGE_RECIPIENTS.
func backupFiles(ctx context.Context, _ *slog.Logger, args []string) error {
	a, err := parseBackupArgs(args)
	if err != nil {
		return err
	}
	store, err := backupStore()
	if err != nil {
		return err
	}
	b := filebackup.Backup{Store: store, Dir: a.dir, Time: a.time}
	if b.Recipients, err = filebackup.ParseRecipients(os.Getenv("BACKUP_AGE_RECIPIENTS")); err != nil {
		return fmt.Errorf("BACKUP_AGE_RECIPIENTS: %w", err)
	}
	var before filebackup.Gone
	if a.kept != "" {
		if b.Kept, err = readFile(a.kept, filebackup.ReadKept); err != nil {
			return err
		}
		if before, err = readFile(a.gone, filebackup.ReadGone); err != nil {
			// Only when to delete is lost: later than need be, then.
			fmt.Printf("what is gone from the app can't be read (%v), and is counted from today\n", err)
			before = nil
		}
	}
	made, err := b.Make(ctx)
	if made.List != "" {
		fmt.Printf("%d files, %d of them new (%.1f MB)\n", made.Files, made.New, float64(made.Bytes)/1e6)
	}
	if err != nil || b.Kept == nil {
		return err
	}
	gone, expired := b.Kept.After(before, time.Now(), a.keepDays)
	return a.write(gone, expired)
}

// backupArgs are backup-files' flags.
type backupArgs struct {
	dir, time           string
	kept, gone, expired string
	keepDays            int
}

func parseBackupArgs(args []string) (backupArgs, error) {
	var a backupArgs
	fs := flag.NewFlagSet("backup-files", flag.ContinueOnError)
	fs.StringVar(&a.dir, "dir", "", "the backup folder")
	fs.StringVar(&a.time, "time", "", "the backup's name, a time")
	fs.StringVar(&a.kept, "kept", "", "a file naming what is kept already")
	fs.StringVar(&a.gone, "gone", "", "a file of what is kept and gone from the app")
	fs.StringVar(&a.expired, "expired", "", "a file to name what can be deleted in")
	fs.IntVar(&a.keepDays, "keep-days", 0, "how long a backup is kept; 0 is for good")
	if err := fs.Parse(args); err != nil {
		return a, err
	}
	// The three files go together, or none does.
	together := (a.kept == "") == (a.gone == "") && (a.kept == "") == (a.expired == "")
	if a.dir == "" || a.time == "" || fs.NArg() > 0 || !together {
		return a, errors.New("usage: backup-files --dir=<folder> --time=<time> " +
			"[--kept=<file> --gone=<file> --expired=<file> --keep-days=<days>]")
	}
	return a, nil
}

// write tells the caller what is gone from the app, and which files no backup
// has any more.
func (a backupArgs) write(gone filebackup.Gone, expired []string) error {
	var lines bytes.Buffer
	if err := gone.Write(&lines); err != nil {
		return err
	}
	if err := os.WriteFile(a.gone, lines.Bytes(), 0o600); err != nil {
		return err
	}
	if len(expired) > 0 {
		fmt.Printf("to delete, since no backup has them any more: %d\n", len(expired))
	}
	return os.WriteFile(a.expired, []byte(strings.Join(append(expired, ""), "\n")), 0o600)
}

// readFile reads a file the script made; one that isn't there is empty.
func readFile[T any](name string, read func(io.Reader) (T, error)) (T, error) {
	f, err := os.Open(filepath.Clean(name))
	if errors.Is(err, os.ErrNotExist) {
		return read(strings.NewReader(""))
	}
	if err != nil {
		var none T
		return none, err
	}
	defer f.Close() //nolint:errcheck // only read
	return read(f)
}

// backupStore is the app's bucket, as the scripts name it.
func backupStore() (*storage.S3Storage, error) {
	return storage.NewS3Storage(storage.S3Config{
		Bucket:         os.Getenv("STORE_S3_BUCKET"),
		Region:         os.Getenv("STORE_S3_REGION"),
		Endpoint:       os.Getenv("STORE_S3_ENDPOINT"),
		AccessKey:      os.Getenv("STORE_S3_ACCESS_KEY"),
		Secret:         os.Getenv("STORE_S3_SECRET_KEY"),
		ForcePathStyle: true,
	})
}
