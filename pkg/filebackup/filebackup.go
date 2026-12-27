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
	"cmp"
	"compress/gzip"
	"context"
	"crypto/md5" //nolint:gosec // S3's own digest of a file, to compare with
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"mime"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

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
	batch    = 1000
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

// Kept are the files stored already, where the backups are kept.
type Kept struct {
	all  []name // in order
	seen []bool // which of them the backup being made lists
}

// ReadKept reads their names, a line each, as `rclone lsf` or find print
// them.
func ReadKept(r io.Reader) (*Kept, error) {
	k := &Kept{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		if n, ok := parseName(lines.Text()); ok {
			k.all = append(k.all, n)
		}
	}
	slices.SortFunc(k.all, name.compare)
	k.seen = make([]bool, len(k.all))
	return k, lines.Err()
}

// list says whether a file is kept, and notes that a backup lists it.
func (k *Kept) list(n name) bool {
	if k == nil {
		return false
	}
	i, ok := slices.BinarySearchFunc(k.all, n, name.compare)
	if ok {
		k.seen[i] = true
	}
	return ok
}

// Gone are the kept files that the app no longer has, and the day of the
// first backup without them. One can be deleted once every backup from
// before that day has been.
type Gone map[name]time.Time

// ReadGone reads what Write wrote.
func ReadGone(r io.Reader) (Gone, error) {
	g := Gone{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		file, day, _ := strings.Cut(lines.Text(), " ")
		n, ok := parseName(file)
		since, err := time.Parse(time.DateOnly, day)
		if !ok || err != nil {
			return nil, fmt.Errorf("%q isn't a file and a day", lines.Text())
		}
		g[n] = since
	}
	return g, lines.Err()
}

// Write writes a line for each: the file and the day.
func (g Gone) Write(w io.Writer) error {
	for _, n := range slices.SortedFunc(maps.Keys(g), name.compare) {
		if _, err := fmt.Fprintln(w, n, g[n].Format(time.DateOnly)); err != nil {
			return err
		}
	}
	return nil
}

// After is what is gone after this backup, given what was gone before it, and
// which of those files no backup has any more when each is kept for days (0:
// for good). Two days more, since a backup is deleted some hours after its
// time is up.
func (k *Kept) After(before Gone, now time.Time, days int) (gone Gone, expired []string) {
	gone = Gone{}
	today := now.UTC().Truncate(24 * time.Hour)
	for i, n := range k.all {
		if k.seen[i] {
			continue
		}
		since, ok := before[n]
		if !ok || since.After(today) {
			since = today
		}
		if days > 0 && !since.AddDate(0, 0, days+2).After(today) {
			expired = append(expired, n.String())
			continue
		}
		gone[n] = since
	}
	return gone, expired
}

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
	list := filepath.Join(b.Dir, "kiflet_"+b.Time+"_objects.list.gz"+b.ext())
	var (
		made   Made
		failed failures
	)
	err := create(list, func(w io.Writer) error {
		return b.sealed(w, func(w io.Writer) error {
			z := gzip.NewWriter(w)
			enc := json.NewEncoder(z)
			keep := func(found []storage.Object) error {
				for i, ok := range b.copyAll(ctx, found, &made, &failed) {
					if !ok {
						continue
					}
					o := found[i]
					made.Files++
					if err := enc.Encode(entry{Key: o.Key, Size: o.Size, ETag: o.ETag, File: b.name(o).String()}); err != nil {
						return err
					}
				}
				if failed.n >= tooMany {
					return failed.err()
				}
				return ctx.Err()
			}
			found, last := make([]storage.Object, 0, batch), ""
			for o, err := range b.Store.List(ctx) {
				if err != nil {
					return fmt.Errorf("listing the bucket: %w", err)
				}
				if o.Key <= last { // which a restore couldn't read
					return fmt.Errorf("the bucket isn't listed in order: %q after %q", o.Key, last)
				}
				last = o.Key
				if found = append(found, o); len(found) == batch {
					if err := keep(found); err != nil {
						return err
					}
					found = found[:0]
				}
			}
			if err := keep(found); err != nil {
				return err
			}
			return z.Close()
		})
	})
	if err != nil {
		return Made{}, err
	}
	made.List = list
	return made, failed.err()
}

// copyAll copies those of a batch that aren't kept, and says which are now.
func (b Backup) copyAll(ctx context.Context, found []storage.Object, made *Made, failed *failures) []bool {
	kept := make([]bool, len(found))
	var mu sync.Mutex
	each(ctx, len(found), failed, func(i int) error {
		o := found[i]
		n := b.name(o)
		mu.Lock()
		kept[i] = b.Kept.list(n)
		mu.Unlock()
		if kept[i] {
			return nil
		}
		isNew, err := b.copy(ctx, o, n)
		mu.Lock()
		defer mu.Unlock()
		if errors.Is(err, storage.ErrFileNotFound) {
			made.Vanished++
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", o.Key, err)
		}
		kept[i] = true
		if isNew {
			made.New++
			made.Bytes += o.Size
		}
		return nil
	})
	return kept
}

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
	h := sha256.New()
	var to []string
	for _, r := range b.Recipients {
		to = append(to, fmt.Sprint(r))
	}
	slices.Sort(to)
	_, _ = fmt.Fprintf(h, "%q %q %d %q", to, o.Key, o.Size, o.ETag)
	return name{sum: [16]byte(h.Sum(nil)), encrypted: len(b.Recipients) > 0}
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
	defer r.Close() //nolint:errcheck // only read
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
	next, stop := iter.Pull2(r.Store.List(ctx))
	defer stop()
	o, err, more := next()
	var (
		waiting []entry
		missing int
		last    string
	)
	flush := func() error {
		var failed failures
		each(ctx, len(waiting), &failed, func(i int) error {
			if err := put(waiting[i]); err != nil {
				return fmt.Errorf("%s: %w", waiting[i].Key, err)
			}
			return nil
		})
		waiting = waiting[:0]
		return cmp.Or(ctx.Err(), failed.err())
	}
	for e, bad := range r.read() {
		if bad != nil {
			return done, nil, fmt.Errorf("%s: %w", r.List, bad)
		}
		if e.Key <= last && done.Files > 0 {
			return done, nil, fmt.Errorf("%s: it isn't in order at %q", r.List, e.Key)
		}
		last = e.Key
		done.Files++
		for more && err == nil && o.Key < e.Key {
			extra = append(extra, o.Key)
			o, err, more = next()
		}
		if err != nil {
			return done, nil, fmt.Errorf("listing the bucket: %w", err)
		}
		if more && o.Key == e.Key {
			same := o.Size == e.Size && o.ETag == e.ETag
			o, err, more = next()
			if same {
				continue
			}
		}
		done.Put++
		if _, err := os.Stat(r.path(e)); err != nil {
			missing++
			continue
		}
		if waiting = append(waiting, e); len(waiting) == batch {
			if err := flush(); err != nil {
				return done, nil, err
			}
		}
	}
	for ; more && err == nil; o, err, more = next() {
		extra = append(extra, o.Key)
	}
	if err != nil {
		return done, nil, fmt.Errorf("listing the bucket: %w", err)
	}
	done.Gone = len(extra)
	if err := flush(); err != nil {
		return done, nil, err
	}
	if missing > 0 {
		return done, nil, fmt.Errorf("%w: %d of the %d to put back", ErrNotFetched, missing, done.Put)
	}
	return done, extra, nil
}

func (r Restore) path(e entry) string {
	return filepath.Join(filepath.Dir(r.List), Folder, filepath.FromSlash(e.File))
}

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

func (r Restore) unsealed(f io.Reader, name string) (io.Reader, error) {
	if !strings.HasSuffix(name, ".age") {
		return f, nil
	}
	if len(r.Identities) == 0 {
		return nil, errors.New("it is encrypted, and there is no private key to read it with")
	}
	return age.Decrypt(f, r.Identities...)
}

// read is the backup's list. An error is the last of it.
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
		for dec := json.NewDecoder(z); ; {
			var e entry
			err := dec.Decode(&e)
			if err == io.EOF {
				return
			}
			if _, ok := parseName(e.File); err == nil && !ok {
				err = fmt.Errorf("%q isn't a file of a backup", e.File)
			}
			if !yield(e, err) || err != nil {
				return
			}
		}
	}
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
