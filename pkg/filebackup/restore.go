package filebackup

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/storage"
)

// Restore makes the bucket what a backup's list says it was.
type Restore struct {
	Store Store
	// List is the backup's list; the files are in objects/ beside it.
	List string
	// Identities are the private keys to try.
	Identities []age.Identity
}

// Restored says what a restore did, or would do.
type Restored struct {
	Files int // in the backup
	Put   int // missing from the bucket, or different there
	Gone  int // in the bucket and not in the backup, and deleted
}

// ErrNotFetched is a backup whose files aren't all beside its list.
var ErrNotFetched = errors.New("not all of the backup's files are here")

// Check reads everything Run would put in the bucket, and changes nothing.
func (r Restore) Check(ctx context.Context) (Restored, error) {
	done, _, err := r.compare(ctx, func(e entry) error {
		_, err := r.open(e)
		return err
	})
	return done, err
}

// Run puts back what the bucket lacks or has different, and then deletes what
// the backup doesn't have. If any file isn't here it changes nothing.
func (r Restore) Run(ctx context.Context) (Restored, error) {
	done, _, err := r.compare(ctx, func(entry) error { return nil })
	if err != nil {
		return done, err
	}
	done, extra, err := r.compare(ctx, func(e entry) error {
		body, err := r.open(e)
		if err != nil {
			return err
		}
		_, err = r.Store.Upload(ctx, e.Key, bytes.NewReader(body),
			cmp.Or(mime.TypeByExtension(path.Ext(e.Key)), "application/octet-stream"))
		return err
	})
	if err != nil {
		return done, err
	}
	var failed failures
	each(ctx, len(extra), &failed, func(i int) error { return r.Store.Delete(ctx, extra[i]) })
	return done, cmp.Or(ctx.Err(), failed.err())
}

// compare reads the backup's list and the bucket side by side, calls put for
// each file the bucket lacks or has different, and returns the keys that only
// the bucket has. It stops at the first batch with an error, but for files
// that aren't here, which it counts to the end.
func (r Restore) compare(ctx context.Context, put func(entry) error) (done Restored, extra []string, err error) {
	var waiting []entry
	missing := 0
	for p, err := range r.sideBySide(ctx) {
		if err != nil {
			return done, nil, err
		}
		if p.listed == nil {
			extra = append(extra, p.found.Key)
			continue
		}
		done.Files++
		if p.same() {
			continue
		}
		done.Put++
		if _, err := os.Stat(r.path(*p.listed)); err != nil {
			missing++
			continue
		}
		if waiting = append(waiting, *p.listed); len(waiting) == batch {
			if err := putAll(ctx, waiting, put); err != nil {
				return done, nil, err
			}
			waiting = waiting[:0]
		}
	}
	done.Gone = len(extra)
	if err := putAll(ctx, waiting, put); err != nil {
		return done, nil, err
	}
	if missing > 0 {
		return done, nil, fmt.Errorf("%w: %d of the %d to put back", ErrNotFetched, missing, done.Put)
	}
	return done, extra, nil
}

// putAll calls put for each of a batch.
func putAll(ctx context.Context, batch []entry, put func(entry) error) error {
	var failed failures
	each(ctx, len(batch), &failed, func(i int) error {
		if err := put(batch[i]); err != nil {
			return fmt.Errorf("%s: %w", batch[i].Key, err)
		}
		return nil
	})
	return cmp.Or(ctx.Err(), failed.err())
}

// pair is what the backup's list and the bucket have under one key: nil for the one that
// has nothing.
type pair struct {
	listed *entry
	found  *storage.Object
}

func (p pair) same() bool {
	return p.listed != nil && p.found != nil && p.found.Size == p.listed.Size && p.found.ETag == p.listed.ETag
}

// sideBySide is every key of either, in order. An error is the last of it.
func (r Restore) sideBySide(ctx context.Context) iter.Seq2[pair, error] {
	return func(yield func(pair, error) bool) {
		nextListed, stop := iter.Pull2(r.read())
		defer stop()
		nextFound, stop := iter.Pull2(r.Store.List(ctx))
		defer stop()
		e, listErr, listed := nextListed()
		o, bucketErr, found := nextFound()
		for listed || found {
			if listErr != nil {
				yield(pair{}, fmt.Errorf("%s: %w", r.List, listErr))
				return
			}
			if bucketErr != nil {
				yield(pair{}, fmt.Errorf("listing the bucket: %w", bucketErr))
				return
			}
			var p pair
			first := order(e.Key, listed, o.Key, found)
			if first <= 0 {
				p.listed = new(e)
				e, listErr, listed = nextListed()
			}
			if first >= 0 {
				p.found = new(o)
				o, bucketErr, found = nextFound()
			}
			if !yield(p, nil) {
				return
			}
		}
	}
}

// order is which of two keys comes first: below 0 for a, above for b, 0 when they are the
// same. One that isn't there comes last.
func order(a string, hasA bool, b string, hasB bool) int {
	switch {
	case !hasB:
		return -1
	case !hasA:
		return 1
	}
	return strings.Compare(a, b)
}

// path is where a file of the backup is.
func (r Restore) path(e entry) string {
	return filepath.Join(filepath.Dir(r.List), Folder, filepath.FromSlash(e.File))
}

// open is a file of the backup, whole.
func (r Restore) open(e entry) ([]byte, error) {
	f, err := os.Open(r.path(e))
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // only read
	plain, err := r.unsealed(f, e.File)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(plain)
	if err != nil {
		return nil, err
	}
	return body, check(body, e.Size, e.ETag)
}

// unsealed is what a file holds, decrypted if it is encrypted.
func (r Restore) unsealed(f io.Reader, name string) (io.Reader, error) {
	if !strings.HasSuffix(name, ".age") {
		return f, nil
	}
	if len(r.Identities) == 0 {
		return nil, errors.New("it is encrypted, and there is no private key to read it with")
	}
	return age.Decrypt(f, r.Identities...)
}

// read is the backup's list, in the order of its keys. An error is the last of it.
func (r Restore) read() iter.Seq2[entry, error] {
	return func(yield func(entry, error) bool) {
		f, err := os.Open(r.List)
		if err != nil {
			yield(entry{}, err)
			return
		}
		defer f.Close() //nolint:errcheck // only read
		plain, err := r.unsealed(f, r.List)
		if err != nil {
			yield(entry{}, err)
			return
		}
		z, err := gzip.NewReader(plain)
		if err != nil {
			yield(entry{}, err)
			return
		}
		lines := json.NewDecoder(z)
		for e, last := (entry{}), ""; ; last = e.Key {
			e, err = following(last, lines)
			if errors.Is(err, io.EOF) {
				return
			}
			if !yield(e, err) || err != nil {
				return
			}
		}
	}
}

// following is the next line of a list, after the one whose key was last.
func following(last string, lines *json.Decoder) (e entry, err error) {
	if err := lines.Decode(&e); err != nil {
		return entry{}, err
	}
	if _, ok := parseName(e.File); !ok {
		return entry{}, fmt.Errorf("%q isn't a file of a backup", e.File)
	}
	if e.Key <= last {
		return entry{}, fmt.Errorf("it isn't in order at %q", e.Key)
	}
	return e, nil
}
