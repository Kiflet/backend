package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestNew(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, tt := range map[string]struct {
		cfg    Config
		folder string // made for it; none for one that is refused
	}{
		"a folder":        {Config{Type: "local", Folder: "files/of/kiflet"}, "files/of/kiflet"},
		"no folder":       {Config{Type: "local"}, "uploads"},
		"nothing set":     {Config{}, "uploads"},
		"one there isn't": {Config{Type: "tape"}, ""},
	} {
		s, err := New(tt.cfg)
		if tt.folder == "" {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		if _, ok := s.(*Local); !ok || err != nil {
			t.Errorf("%s: %T, %v", name, s, err)
		}
		if _, err := os.Stat(tt.folder); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	s, err := New(Config{Type: "s3", S3: S3Config{Bucket: "files", AccessKey: "key", Secret: "secret"}})
	if _, ok := s.(*S3); !ok || err != nil {
		t.Errorf("a bucket: %T, %v", s, err)
	}
}

func local(t *testing.T) *Local {
	t.Helper()
	s, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func read(t *testing.T, s Storage, path string) []byte {
	t.Helper()
	r, err := s.Download(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLocal(t *testing.T) {
	s, ctx := local(t), t.Context()
	big := bytes.Repeat([]byte("a picture "), 1<<20)
	for _, tt := range []struct {
		path string
		body []byte
	}{
		{"a.jpg", []byte("a picture")},
		{"tenant/load/a.jpg", []byte("another")},
		{"tenant/load/a.jpg", big}, // in place of it
		{"/tenant/b.jpg", nil},
	} {
		path, err := s.Upload(ctx, tt.path, bytes.NewReader(tt.body), "image/jpeg")
		if err != nil || path != tt.path {
			t.Fatalf("%s: kept as %q, %v", tt.path, path, err)
		}
		if got := read(t, s, path); !bytes.Equal(got, tt.body) {
			t.Errorf("%s: %d bytes, want %d", path, len(got), len(tt.body))
		}
	}
	if err := s.Delete(ctx, "a.jpg"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Download(ctx, "a.jpg"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("a deleted file: %v", err)
	}
	if err := s.Delete(ctx, "a.jpg"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("deleting it again: %v", err)
	}
}

// TestLocalStaysInside its folder, whatever it is asked for.
func TestLocalStaysInside(t *testing.T) {
	s, ctx := local(t), t.Context()
	for _, path := range []string{"", "..", "../etc/passwd", "a/../../etc/passwd"} {
		_, up := s.Upload(ctx, path, strings.NewReader("x"), "text/plain")
		_, down := s.Download(ctx, path)
		for name, err := range map[string]error{"upload": up, "download": down, "delete": s.Delete(ctx, path)} {
			if !errors.Is(err, ErrInvalidPath) {
				t.Errorf("%s %q: %v", name, path, err)
			}
		}
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.root.Name(), "link")); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Download(ctx, "link"); err == nil {
		r.Close()
		t.Error("a link led outside the folder")
	}
}

func TestLocalSideBySide(t *testing.T) {
	s := local(t)
	var wg sync.WaitGroup
	for _, name := range strings.Split("abcdefghij", "") {
		wg.Go(func() {
			path := "together/" + name
			if _, err := s.Upload(t.Context(), path, strings.NewReader(name), "text/plain"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, name := range strings.Split("abcdefghij", "") {
		if got := read(t, s, "together/"+name); string(got) != name {
			t.Errorf("%s holds %q", name, got)
		}
	}
}
