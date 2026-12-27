package filebackup

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // as S3 does
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/storage"
)

// bucket is a store in memory.
type bucket struct {
	mu      sync.Mutex
	files   map[string]string
	types   map[string]string
	fetched int
	// vanish are listed and gone when asked for; lie has another ETag on
	// record than its content's.
	vanish, lie string
	backwards   bool
	// listErr ends a listing halfway.
	listErr error
}

func holding(files map[string]string) *bucket {
	return &bucket{files: maps.Clone(files), types: map[string]string{}}
}

func (b *bucket) List(context.Context) iter.Seq2[storage.Object, error] {
	return func(yield func(storage.Object, error) bool) {
		b.mu.Lock()
		var found []storage.Object
		for _, k := range slices.Sorted(maps.Keys(b.files)) {
			sum := md5.Sum([]byte(b.files[k])) //nolint:gosec // as S3 does
			etag := hex.EncodeToString(sum[:])
			if k == b.lie {
				etag = strings.Repeat("0", 32)
			}
			found = append(found, storage.Object{Key: k, Size: int64(len(b.files[k])), ETag: etag})
		}
		b.mu.Unlock()
		if b.backwards {
			slices.Reverse(found)
		}
		for i, o := range found {
			if b.listErr != nil && i == len(found)/2 {
				yield(storage.Object{}, b.listErr)
				return
			}
			if !yield(o, nil) {
				return
			}
		}
	}
}

func (b *bucket) Download(_ context.Context, key string) (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fetched++
	if body, ok := b.files[key]; ok && key != b.vanish {
		return io.NopCloser(strings.NewReader(body)), nil
	}
	return nil, storage.ErrFileNotFound
}

func (b *bucket) Upload(_ context.Context, key string, r io.Reader, contentType string) (string, error) {
	body, err := io.ReadAll(r)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files[key], b.types[key] = string(body), contentType
	return key, err
}

func (b *bucket) Delete(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.files, key)
	return nil
}

func key(t *testing.T) *age.X25519Identity {
	t.Helper()
	k, err := age.GenerateX25519Identity() //nolint:staticcheck // the usual age-keygen's kind
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func makeBackup(t *testing.T, b Backup) Made {
	t.Helper()
	made, err := b.Make(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return made
}

// stored are the names under objects/ in a backup folder.
func stored(t *testing.T, dir string) map[string]bool {
	t.Helper()
	all := map[string]bool{}
	root := filepath.Join(dir, Folder)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return all // before the first
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			all[filepath.ToSlash(rel)] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

var some = map[string]string{
	"acme/pods/1/photo.jpg":      "the first photo",
	"acme/pods/1/signature.png":  "a signature",
	"zeray/pods/2/photo.jpg":     "the first photo", // the same bytes, another file
	"zeray/shipments/3/bill.pdf": "",
}

// TestEachFileIsStoredOnce: a second night fetches only what is new, and each
// night's backup restores the files of that night.
func TestEachFileIsStoredOnce(t *testing.T) {
	ctx, dir, k := context.Background(), t.TempDir(), key(t)
	b := holding(some)
	to := []age.Recipient{k.Recipient()}
	first := makeBackup(t, Backup{Store: b, Dir: dir, Time: "1", Recipients: to})
	if first.Files != 4 || first.New != 4 || b.fetched != 4 {
		t.Errorf("the first night: %+v, %d fetched, want 4 of each", first, b.fetched)
	}

	b.files["acme/pods/4/photo.jpg"] = "a new photo"
	b.files["acme/pods/1/signature.png"] = "another signature"
	delete(b.files, "zeray/pods/2/photo.jpg")
	b.fetched = 0
	second := makeBackup(t, Backup{Store: b, Dir: dir, Time: "2", Recipients: to})
	if second.Files != 4 || second.New != 2 || b.fetched != 2 {
		t.Errorf("the second night: %+v, %d fetched, want 4 files and 2 new", second, b.fetched)
	}
	if n := len(stored(t, dir)); n != 6 {
		t.Errorf("%d files stored, want 6: the first night's 4 and 2 more", n)
	}

	secondNight := maps.Clone(b.files)
	for _, night := range []struct {
		list string
		want map[string]string
		put  int
		gone int
	}{{first.List, some, 2, 1}, {second.List, secondNight, 2, 1}} {
		r := Restore{Store: b, List: night.list, Identities: []age.Identity{k}}
		before := maps.Clone(b.files)
		would, err := r.Check(ctx)
		if err != nil || !maps.Equal(b.files, before) {
			t.Fatalf("the check: %v, or it changed something", err)
		}
		done, err := r.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(b.files, night.want) {
			t.Errorf("restored %v, want %v", b.files, night.want)
		}
		if done != would || done.Files != 4 || done.Put != night.put || done.Gone != night.gone {
			t.Errorf("%+v, and the check said %+v, want %d put back and %d deleted", done, would, night.put, night.gone)
		}
	}
	if got := b.types["acme/pods/1/signature.png"]; got != "image/png" {
		t.Errorf("a signature is put back as %q", got)
	}
}

// kept reads the names of stored files as backup.sh passes them.
func kept(t *testing.T, names map[string]bool) *Kept {
	t.Helper()
	k, err := ReadKept(strings.NewReader("a/stray.txt\n" + strings.Join(slices.Collect(maps.Keys(names)), "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// TestWhatIsKeptElsewhere: files that are off the machine already aren't
// fetched again, and the backup lists them all the same.
func TestWhatIsKeptElsewhere(t *testing.T) {
	b := holding(some)
	first := t.TempDir()
	makeBackup(t, Backup{Store: b, Dir: first, Time: "1"})
	have := stored(t, first)
	delete(have, slices.Sorted(maps.Keys(have))[0]) // one was lost there
	b.fetched = 0
	dir := t.TempDir()
	made := makeBackup(t, Backup{Store: b, Dir: dir, Time: "2", Kept: kept(t, have)})
	if made.Files != 4 || made.New != 1 || b.fetched != 1 {
		t.Errorf("%+v, %d fetched, want only the lost one", made, b.fetched)
	}

	// Which can't be restored until the others are fetched.
	b.files = map[string]string{"new.jpg": "since"}
	r := Restore{Store: b, List: made.List}
	if _, err := r.Run(context.Background()); !errors.Is(err, ErrNotFetched) || len(b.files) != 1 {
		t.Errorf("%v, %v: want it refused, and nothing changed", err, b.files)
	}
}

// TestNoBackupLosesAFile: over 60 nights of files coming, going and coming
// back, with backups kept for 10 days, every backup there is can be restored
// in full, and what none of them lists is deleted in the end.
func TestNoBackupLosesAFile(t *testing.T) {
	const days = 10
	dir := t.TempDir()
	b := holding(some)
	night := time.Date(2027, 1, 1, 2, 15, 0, 0, time.UTC)
	gone := ""
	type made struct {
		at   time.Time
		list string
		had  map[string]string
	}
	var backups []made
	deleted := 0
	for i := range 60 {
		night = night.AddDate(0, 0, 1)
		b.files["acme/pods/9/"+strings.Repeat("x", i%7+1)+".jpg"] = strings.Repeat("y", i%5)
		if i%3 == 0 {
			delete(b.files, slices.Sorted(maps.Keys(b.files))[i%len(b.files)])
		}
		switch i {
		case 20: // deleted, and back a week later
			delete(b.files, "zeray/pods/2/photo.jpg")
		case 27:
			b.files["zeray/pods/2/photo.jpg"] = some["zeray/pods/2/photo.jpg"]
		case 40:
			b.files = map[string]string{"zeray/only.jpg": "the last"}
		}
		k := kept(t, stored(t, dir))
		list := makeBackup(t, Backup{Store: b, Dir: dir, Time: night.Format("20060102"), Kept: k}).List
		backups = append(backups, made{night, list, maps.Clone(b.files)})
		// As backup.sh's find -mtime +10 does it.
		for len(backups) > 0 && night.Sub(backups[0].at) >= (days+1)*24*time.Hour {
			backups = backups[1:]
		}
		before, err := ReadGone(strings.NewReader(gone))
		if err != nil {
			t.Fatal(err)
		}
		after, expired := k.After(before, night, days)
		for _, name := range expired {
			deleted++
			if err := os.Remove(filepath.Join(dir, Folder, name)); err != nil {
				t.Fatal(err)
			}
		}
		var w strings.Builder
		if err := after.Write(&w); err != nil {
			t.Fatal(err)
		}
		gone = w.String()
		for _, one := range backups {
			empty := holding(nil)
			empty.files = map[string]string{}
			if _, err := (Restore{Store: empty, List: one.list}).Run(context.Background()); err != nil || !maps.Equal(empty.files, one.had) {
				t.Fatalf("on %s, the backup of %s: %v, or not the files of that night", night.Format(time.DateOnly), one.at.Format(time.DateOnly), err)
			}
		}
	}
	if deleted == 0 || len(stored(t, dir)) > 20 {
		t.Errorf("%d deleted and %d stored: what no backup lists stays", deleted, len(stored(t, dir)))
	}

	// Kept for good.
	k := kept(t, map[string]bool{"ab/" + strings.Repeat("0", 30) + ".age": true})
	if after, expired := k.After(nil, night, 0); len(expired) > 0 || len(after) != 1 {
		t.Errorf("%v expired, with backups kept for good", expired)
	}
	if after, expired := k.After(after(t, "ab/"+strings.Repeat("0", 30)+".age 2020-01-01\n"), night, days); len(expired) != 1 || expired[0] != "ab/"+strings.Repeat("0", 30)+".age" || len(after) > 0 {
		t.Errorf("%v expired and %v left, want the one gone since 2020", expired, after)
	}
}

func after(t *testing.T, lines string) Gone {
	t.Helper()
	g, err := ReadGone(strings.NewReader(lines))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestNothingIsReadable: neither what is stored nor what it is called tells
// whoever keeps it anything, and another key doesn't open it.
func TestNothingIsReadable(t *testing.T) {
	dir, k := t.TempDir(), key(t)
	b := holding(some)
	made := makeBackup(t, Backup{Store: b, Dir: dir, Time: "1", Recipients: []age.Recipient{k.Recipient()}})
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v", p, info.Mode().Perm())
		}
		body, err := os.ReadFile(p) //nolint:gosec // the test's own folder
		if err != nil {
			return err
		}
		for _, secret := range []string{"acme", "zeray", "photo", "signature"} {
			if strings.Contains(p, secret) || bytes.Contains(body, []byte(secret)) {
				t.Errorf("%s tells of %q", p, secret)
			}
		}
		if !bytes.HasPrefix(body, []byte("age-encryption.org/v1\n")) {
			t.Errorf("%s isn't encrypted", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][]age.Identity{"another key": {key(t)}, "no key": nil} {
		b.files = map[string]string{}
		if _, err := (Restore{Store: b, List: made.List, Identities: ids}).Run(context.Background()); err == nil || len(b.files) > 0 {
			t.Errorf("%s: %v, want it refused", name, err)
		}
	}
	// New keys: every file is stored for them, or the old ones would have to
	// be kept for as long as the files.
	if again := makeBackup(t, Backup{Store: holding(some), Dir: dir, Time: "2", Recipients: []age.Recipient{key(t).Recipient()}}); again.New != 4 {
		t.Errorf("after a change of keys %d files are stored, want all 4", again.New)
	}
}

// TestDamage: a stored file that was changed is found before anything is
// replaced.
func TestDamage(t *testing.T) {
	dir := t.TempDir()
	b := holding(some)
	made := makeBackup(t, Backup{Store: b, Dir: dir, Time: "1"})
	for name := range stored(t, dir) {
		if err := os.WriteFile(filepath.Join(dir, Folder, name), []byte("the first phot0"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.files = map[string]string{}
	r := Restore{Store: b, List: made.List}
	if _, err := r.Check(context.Background()); err == nil {
		t.Error("the check doesn't see it")
	}
	if _, err := r.Run(context.Background()); err == nil || len(b.files) > 0 {
		t.Errorf("%v, and the bucket has %v", err, b.files)
	}
}

// TestWhatCannotBeCopied: a file deleted meanwhile is left out; one that
// isn't what the store has on record is an error, and doesn't cost the rest;
// a bucket that can't be listed makes no backup.
func TestWhatCannotBeCopied(t *testing.T) {
	dir := t.TempDir()
	b := holding(some)
	b.vanish = "acme/pods/1/photo.jpg"
	if made := makeBackup(t, Backup{Store: b, Dir: dir, Time: "1"}); made.Files != 3 || made.Vanished != 1 {
		t.Errorf("%+v, want 3 files and 1 vanished", made)
	}
	b.vanish, b.lie = "", "zeray/pods/2/photo.jpg"
	made, err := Backup{Store: b, Dir: dir, Time: "2"}.Make(context.Background())
	if err == nil || !strings.Contains(err.Error(), b.lie) || made.Files != 3 {
		t.Errorf("%+v, %v: want the other 3, and an error naming it", made, err)
	}
	if _, err := os.Stat(made.List); err != nil {
		t.Error("the other three weren't kept")
	}
	b.listErr = errors.New("no route to host")
	if made, err := (Backup{Store: b, Dir: dir, Time: "3"}).Make(context.Background()); err == nil || made.List != "" {
		t.Errorf("%+v, %v: want no backup", made, err)
	}
	b.listErr, b.backwards = nil, true
	if made, err := (Backup{Store: b, Dir: dir, Time: "3"}).Make(context.Background()); err == nil || made.List != "" {
		t.Errorf("%+v, %v: want no backup of a bucket listed backwards", made, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*_3_*")); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".partial-*")); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
}

// TestALotOfFiles: more than a batch, of the backup and of the restore.
func TestALotOfFiles(t *testing.T) {
	files := map[string]string{}
	for i := range 2*batch + 7 {
		files[fmt.Sprintf("acme/%d.jpg", i)] = fmt.Sprint(i)
	}
	dir := t.TempDir()
	made := makeBackup(t, Backup{Store: holding(files), Dir: dir, Time: "1"})
	if made.Files != len(files) || made.New != len(files) {
		t.Errorf("%+v, want %d", made, len(files))
	}
	b := holding(map[string]string{"acme/0.jpg": "0", "acme/5.jpg": "changed", "zeray/1.jpg": "since"})
	done, err := Restore{Store: b, List: made.List}.Run(context.Background())
	if err != nil || !maps.Equal(b.files, files) || done != (Restored{Files: len(files), Put: len(files) - 1, Gone: 1}) {
		t.Errorf("%+v, %v, and %d files in the bucket", done, err, len(b.files))
	}

	// A store that lists and answers nothing else.
	broken := &unreadable{holding(files)}
	if made, err := (Backup{Store: broken, Dir: t.TempDir(), Time: "2"}).Make(context.Background()); err == nil || made.List != "" || !strings.Contains(err.Error(), "more") {
		t.Errorf("%+v, %v: want it given up", made, err)
	}
	if broken.fetched >= len(files) {
		t.Errorf("it tried all %d files", broken.fetched)
	}
}

type unreadable struct{ *bucket }

func (b *unreadable) Download(context.Context, string) (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fetched++
	return nil, errors.New("503")
}

func TestParseRecipients(t *testing.T) {
	a, b := key(t).Recipient().String(), key(t).Recipient().String()
	if rs, err := ParseRecipients(" " + a + "  " + b + "\n"); err != nil || len(rs) != 2 {
		t.Errorf("%v, %v: want two", rs, err)
	}
	hybrid, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if rs, err := ParseRecipients(hybrid.Recipient().String()); err != nil || len(rs) != 1 {
		t.Errorf("a post-quantum key: %v", err)
	}
	if rs, err := ParseRecipients(""); err != nil || len(rs) != 0 {
		t.Errorf("%v, %v: want none", rs, err)
	}
	if _, err := ParseRecipients(a + " age1replacewiththefirstpublickey"); err == nil {
		t.Error("the template's key was accepted")
	}
}
