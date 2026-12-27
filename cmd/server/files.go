package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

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
func backupFiles(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("backup-files", flag.ContinueOnError)
	dir := fs.String("dir", "", "the backup folder")
	at := fs.String("time", "", "the backup's name, a time")
	keptFile := fs.String("kept", "", "a file naming what is kept already")
	goneFile := fs.String("gone", "", "a file of what is kept and gone from the app")
	expiredFile := fs.String("expired", "", "a file to name what can be deleted in")
	days := fs.Int("keep-days", 0, "how long a backup is kept; 0 is for good")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *at == "" || fs.NArg() > 0 || (*keptFile == "") != (*goneFile == "") || (*keptFile == "") != (*expiredFile == "") {
		return errors.New("usage: backup-files --dir=<folder> --time=<time> [--kept=<file> --gone=<file> --expired=<file> --keep-days=<days>]")
	}
	store, err := backupStore()
	if err != nil {
		return err
	}
	b := filebackup.Backup{Store: store, Dir: *dir, Time: *at}
	if b.Recipients, err = filebackup.ParseRecipients(os.Getenv("BACKUP_AGE_RECIPIENTS")); err != nil {
		return fmt.Errorf("BACKUP_AGE_RECIPIENTS: %w", err)
	}
	var before filebackup.Gone
	if *keptFile != "" {
		if b.Kept, err = readFile(*keptFile, filebackup.ReadKept); err != nil {
			return err
		}
		if before, err = readFile(*goneFile, filebackup.ReadGone); err != nil {
			// Only when to delete is lost: later than need be, then.
			_, _ = fmt.Fprintf(out, "what is gone from the app can't be read (%v), and is counted from today\n", err)
			before = nil
		}
	}
	made, err := b.Make(ctx)
	if made.List != "" {
		_, _ = fmt.Fprintf(out, "%d files, %d of them new (%.1f MB)\n", made.Files, made.New, float64(made.Bytes)/1e6)
	}
	if err != nil || b.Kept == nil {
		return err
	}
	gone, expired := b.Kept.After(before, time.Now(), *days)
	var lines bytes.Buffer
	if err := gone.Write(&lines); err != nil {
		return err
	}
	if err := os.WriteFile(*goneFile, lines.Bytes(), 0o600); err != nil {
		return err
	}
	if len(expired) > 0 {
		_, _ = fmt.Fprintf(out, "to delete, since no backup has them any more: %d\n", len(expired))
	}
	return os.WriteFile(*expiredFile, []byte(strings.Join(append(expired, ""), "\n")), 0o600)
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

// restoreFiles is `restore-files [--check] --identity=<file> <list>`. With
// --check it reads all it would put back, and changes nothing.
func restoreFiles(ctx context.Context, args []string, out io.Writer) error {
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
			_, _ = fmt.Fprintf(out, "%d files in the backup: %d to put back, and %d to delete that it doesn't have\n", would.Files, would.Put, would.Gone)
		}
		return err
	}
	done, err := r.Run(ctx)
	if err == nil {
		_, _ = fmt.Fprintf(out, "%d files in the backup: %d put back, and %d deleted that it doesn't have\n", done.Files, done.Put, done.Gone)
	}
	return err
}

func backupStore() (*storage.S3Storage, error) {
	return storage.NewS3Storage(storage.S3Config{
		Bucket: os.Getenv("STORE_S3_BUCKET"), Region: os.Getenv("STORE_S3_REGION"), Endpoint: os.Getenv("STORE_S3_ENDPOINT"),
		AccessKey: os.Getenv("STORE_S3_ACCESS_KEY"), Secret: os.Getenv("STORE_S3_SECRET_KEY"), ForcePathStyle: true,
	})
}
