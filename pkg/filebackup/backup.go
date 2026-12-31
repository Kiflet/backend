package filebackup

import (
	"compress/gzip"
	"context"
	"crypto/md5" //nolint:gosec // S3's own digest of a file, to compare with
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/storage"
)

// Backup is one backup to make.
type Backup struct {
	Store Store
	// Dir is the backup folder, and Time the backup's name in it.
	Dir, Time string
	// Recipients may read it; none leaves it unencrypted.
	Recipients []age.Recipient
	// Kept needn't be copied. Neither need what is in Dir, from a backup that
	// didn't get to where they are kept.
	Kept *Kept
}

// Made says what a backup holds.
type Made struct {
	List string // its file
	// Files is how many it lists, New how many of them it copied, and Bytes
	// the size of those.
	Files, New int
	Bytes      int64
	// Vanished were deleted while it was made.
	Vanished int
}

// Make lists the bucket and copies what isn't kept yet. When some files can't
// be copied, it still writes the backup, without them, and returns an error;
// when the bucket can't be listed, it writes none.
func (b Backup) Make(ctx context.Context) (Made, error) {
	name := filepath.Join(b.Dir, "kiflet_"+b.Time+"_objects.list.gz"+b.ext())
	m := making{Backup: b, made: Made{List: name}}
	err := create(name, func(w io.Writer) error {
		return b.sealed(w, func(w io.Writer) error {
			z := gzip.NewWriter(w)
			m.list = json.NewEncoder(z)
			if err := m.all(ctx); err != nil {
				return err
			}
			return z.Close()
		})
	})
	if err != nil {
		return Made{}, err
	}
	return m.made, m.failed.err()
}

// making is a backup being made.
type making struct {
	Backup

	list   *json.Encoder
	failed failures

	mu   sync.Mutex // for made and Kept, while a batch is copied
	made Made
}

// all goes through the bucket, a batch at a time.
func (m *making) all(ctx context.Context) error {
	found, last := make([]storage.Object, 0, batch), ""
	for o, err := range m.Store.List(ctx) {
		if err != nil {
			return fmt.Errorf("listing the bucket: %w", err)
		}
		if o.Key <= last { // which a restore couldn't read
			return fmt.Errorf("the bucket isn't listed in order: %q after %q", o.Key, last)
		}
		last = o.Key
		if found = append(found, o); len(found) == batch {
			if err := m.keep(ctx, found); err != nil {
				return err
			}
			found = found[:0]
		}
	}
	return m.keep(ctx, found)
}

// keep copies those of a batch that aren't kept, and lists the batch.
func (m *making) keep(ctx context.Context, found []storage.Object) error {
	kept := make([]bool, len(found))
	each(ctx, len(found), &m.failed, func(i int) (err error) {
		kept[i], err = m.keepOne(ctx, found[i])
		return err
	})
	for i, o := range found {
		if !kept[i] {
			continue
		}
		m.made.Files++
		if err := m.list.Encode(entry{Key: o.Key, Size: o.Size, ETag: o.ETag, File: m.name(o).String()}); err != nil {
			return err
		}
	}
	if m.failed.n >= tooMany {
		return m.failed.err()
	}
	return ctx.Err()
}

// keepOne copies a file unless it is kept, and says whether it is now: not when it
// was deleted meanwhile.
func (m *making) keepOne(ctx context.Context, o storage.Object) (bool, error) {
	n := m.name(o)
	m.mu.Lock()
	had := m.Kept.list(n)
	m.mu.Unlock()
	if had {
		return true, nil
	}
	isNew, err := m.copy(ctx, o, n)
	m.mu.Lock()
	defer m.mu.Unlock()
	if errors.Is(err, storage.ErrFileNotFound) {
		m.made.Vanished++
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", o.Key, err)
	}
	if isNew {
		m.made.New++
		m.made.Bytes += o.Size
	}
	return true, nil
}

// ext ends the names of what only its recipients may read.
func (b Backup) ext() string {
	if len(b.Recipients) > 0 {
		return ".age"
	}
	return ""
}

// name is what holds an object. It changes with the content, and
// with who may read it: after a change of keys, every file is stored again
// for the new ones. It is a digest, since whoever keeps the backups shouldn't
// learn whose files they are.
func (b Backup) name(o storage.Object) name {
	var to []string
	for _, r := range b.Recipients {
		to = append(to, fmt.Sprint(r))
	}
	slices.Sort(to)
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q", to, o.Key, o.Size, o.ETag))
	return name{sum: [16]byte(sum[:]), encrypted: len(b.Recipients) > 0}
}

// copy keeps one file, unless Dir has it from a backup before, and says
// whether it was new.
func (b Backup) copy(ctx context.Context, o storage.Object, n name) (bool, error) {
	to := filepath.Join(b.Dir, Folder, filepath.FromSlash(n.String()))
	if _, err := os.Stat(to); err == nil {
		return false, nil
	}
	r, err := b.Store.Download(ctx, o.Key)
	if err != nil {
		return false, err
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil {
		return false, err
	}
	if err := check(body, o.Size, o.ETag); err != nil {
		return false, err
	}
	return true, create(to, func(w io.Writer) error {
		return b.sealed(w, func(w io.Writer) error {
			_, err := w.Write(body)
			return err
		})
	})
}

// check says whether these are the file's bytes. (An ETag is a file's MD5
// unless it was uploaded in parts.)
func check(body []byte, size int64, etag string) error {
	sum := md5.Sum(body) //nolint:gosec // S3's own digest
	if int64(len(body)) != size || (len(etag) == 32 && hex.EncodeToString(sum[:]) != etag) {
		return errors.New("its bytes aren't the ones the store has on record")
	}
	return nil
}

// sealed runs write on w, encrypted if there are recipients.
func (b Backup) sealed(w io.Writer, write func(io.Writer) error) error {
	if len(b.Recipients) == 0 {
		return write(w)
	}
	enc, err := age.Encrypt(w, b.Recipients...)
	if err != nil {
		return err
	}
	if err := write(enc); err != nil {
		return err
	}
	return enc.Close()
}
