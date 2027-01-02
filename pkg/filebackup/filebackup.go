// Package filebackup keeps a copy of every file in the app's bucket,
// encrypted, each stored once. A backup is a list of the files there were at
// that moment; the files themselves are shared by every backup that lists
// them, so a night adds only that night's new ones. (An archive a night of
// the new files would do the same, but would have to be kept for as long as
// any one file in it, a deleted company's among them.)
//
// In a backup folder:
//
//	kiflet_<time>_objects.list.gz    a line of JSON for each file: its key in
//	                                 the bucket, its size and ETag, and which
//	                                 file under objects/ holds it
//	objects/ab/cdef…                 the files
//
// With age recipients the list and the files are encrypted to them and end
// in .age. scripts/backup.sh and restore.sh run it.
//
// The bucket grows for as long as the product is used, so neither it nor a
// list is ever held in memory: both are in the order of their keys, and are
// read side by side.
package filebackup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/storage"
)

// Store is the app's bucket. Files are read whole into memory: the app takes
// none over a few megabytes.
type Store interface {
	// List is every file, in the order of their keys.
	List(ctx context.Context) iter.Seq2[storage.Object, error]
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Upload(ctx context.Context, key string, r io.Reader, contentType string) (string, error)
	Delete(ctx context.Context, key string) error
}

const (
	// Folder is where the files are, in a backup folder and in the bucket off
	// the machine.
	Folder = "objects"
	// parallel is how many files are copied at once, of a batch.
	parallel = 8
	// batch is how many are held in memory, by name.
	batch = 1000
	// tooMany files that can't be copied end a backup: the store isn't
	// working, and the rest would only take the night to fail.
	tooMany = 1000
)

// entry is a file in a backup's list.
type entry struct {
	Key  string `json:"key"`
	Size int64  `json:"size"`
	ETag string `json:"etag"`
	File string `json:"file"`
}

// ParseRecipients reads age public keys separated by spaces, post-quantum ones
// (age1pq1…) too.
func ParseRecipients(list string) ([]age.Recipient, error) {
	keys := strings.Fields(list)
	if len(keys) == 0 {
		return nil, nil
	}
	//nolint:staticcheck // age prefers post-quantum keys alone; a distribution's age-keygen may not make them yet
	return age.ParseRecipients(strings.NewReader(strings.Join(keys, "\n")))
}

// name is what a stored file is called: a digest in hex, with a folder for
// each first byte, and .age at the end if it is encrypted.
type name struct {
	sum       [16]byte
	encrypted bool
}

func (n name) String() string {
	hexed := hex.EncodeToString(n.sum[:])
	s := hexed[:2] + "/" + hexed[2:]
	if n.encrypted {
		s += ".age"
	}
	return s
}

// parseName is String's opposite. Anything else under objects/ isn't ours to
// count or delete.
func parseName(s string) (n name, ok bool) {
	s, n.encrypted = strings.CutSuffix(s, ".age")
	if len(s) != 2*len(n.sum)+1 || s[2] != '/' {
		return n, false
	}
	_, err := hex.Decode(n.sum[:], []byte(s[:2]+s[3:]))
	return n, err == nil
}

func (n name) compare(other name) int {
	if c := bytes.Compare(n.sum[:], other.sum[:]); c != 0 || n.encrypted == other.encrypted {
		return c
	}
	if other.encrypted {
		return -1
	}
	return 1
}

// create writes a file only its owner reads, under a temporary name until it
// is whole.
func create(name string, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // renamed by then, if all went well
	w := bufio.NewWriter(f)
	err = write(w)
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// failures counts errors and keeps the first few: more would say the same.
type failures struct {
	mu    sync.Mutex
	n     int
	first []error
}

func (f *failures) add(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n++; len(f.first) < 5 {
		f.first = append(f.first, err)
	}
}

func (f *failures) err() error {
	if f.n > len(f.first) {
		return errors.Join(append(slices.Clone(f.first), fmt.Errorf("and %d more", f.n-len(f.first)))...)
	}
	return errors.Join(f.first...)
}

// each calls do for 0 to n-1, some at once, and goes on past errors.
func each(ctx context.Context, n int, failed *failures, do func(i int) error) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(parallel, n) {
		wg.Go(func() {
			for i := range next {
				if err := do(i); err != nil {
					failed.add(err)
				}
			}
		})
	}
	for i := 0; i < n && ctx.Err() == nil; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
}
