//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/kiflet/backend/pkg/filebackup"
	"github.com/kiflet/backend/pkg/storage"
	"github.com/kiflet/backend/pkg/storage/garage"
)

// TestFilesBackup (operations): a bucket in Garage of more files than one
// listing holds is backed up and, after some were lost, changed and added,
// put back as it was. The order Garage lists them in is what the backup and
// the restore rely on.
func TestFilesBackup(t *testing.T) {
	ctx := context.Background()
	s := objectStoreFor(t)
	// A bucket of its own: a restore deletes what the backup doesn't have.
	plan := s.plan
	plan.Buckets = []garage.Bucket{{Name: "files-backup", Grants: []garage.Grant{{KeyID: s.access, Read: true, Write: true}}}}
	if err := s.admin.Apply(ctx, plan, time.Minute); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewS3Storage(storage.S3Config{
		Bucket: "files-backup", Region: "garage", Endpoint: s.endpoint, AccessKey: s.access, Secret: s.secret, ForcePathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	put := func(files map[string]string) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, len(files))
		slots := make(chan struct{}, 16)
		for key, body := range files {
			slots <- struct{}{}
			wg.Go(func() {
				_, err := store.Upload(ctx, key, strings.NewReader(body), "image/jpeg")
				errs <- err
				<-slots
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	listed := func() map[string]storage.Object {
		t.Helper()
		all := map[string]storage.Object{}
		var keys []string
		for o, err := range store.List(ctx) {
			if err != nil {
				t.Fatal(err)
			}
			all[o.Key] = o
			keys = append(keys, o.Key)
		}
		if !slices.IsSorted(keys) {
			t.Fatal("Garage lists files out of the order of their keys")
		}
		return all
	}

	files := map[string]string{"a/1.jpg": "1", "a-b/1.jpg": "2", "a.b/1.jpg": "3", "a0/1.jpg": "4", "A/1.jpg": "5", "a_b/1.jpg": "6", "a/empty.jpg": ""}
	for i := range 1100 {
		files[fmt.Sprintf("acme/uploads/%d.jpg", i)] = fmt.Sprintf("photo %d", i)
	}
	put(files)
	before := listed()
	if len(before) != len(files) {
		t.Fatalf("%d files listed, want %d", len(before), len(files))
	}

	key, err := age.GenerateHybridIdentity() // a post-quantum key; the unit tests use the older kind
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b := filebackup.Backup{Store: store, Dir: dir, Time: "1", Recipients: []age.Recipient{key.Recipient()}}
	made, err := b.Make(ctx)
	if err != nil || made.Files != len(files) || made.New != len(files) {
		t.Fatalf("%+v, %v: want all %d", made, err, len(files))
	}
	b.Time = "2"
	if again, err := b.Make(ctx); err != nil || again.Files != len(files) || again.New != 0 {
		t.Errorf("a second backup: %+v, %v: want nothing copied", again, err)
	}

	put(map[string]string{"acme/uploads/7.jpg": "changed", "acme/uploads/since.jpg": "new"})
	for _, lost := range []string{"a/1.jpg", "acme/uploads/999.jpg"} {
		if err := store.Delete(ctx, lost); err != nil {
			t.Fatal(err)
		}
	}
	r := filebackup.Restore{Store: store, List: made.List, Identities: []age.Identity{key}}
	want := filebackup.Restored{Files: len(files), Put: 3, Gone: 1}
	if would, err := r.Check(ctx); err != nil || would != want {
		t.Errorf("the check: %+v, %v, want %+v", would, err, want)
	}
	if done, err := r.Run(ctx); err != nil || done != want {
		t.Errorf("the restore: %+v, %v, want %+v", done, err, want)
	}
	if after := listed(); !maps.Equal(after, before) {
		t.Errorf("%d files after the restore, not the %d there were", len(after), len(before))
	}

	r.List = filepath.Join(dir, "kiflet_3_objects.list.gz.age")
	if _, err := r.Run(ctx); err == nil || errors.Is(err, filebackup.ErrNotFetched) {
		t.Errorf("a list that isn't there: %v", err)
	}
}
