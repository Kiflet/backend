package storage

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

// bucketAt is a bucket whose storage answers every call with one status and body.
func bucketAt(t *testing.T, status int, body string) *S3Storage {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body) // a client that went away is the test's to notice
	}))
	t.Cleanup(srv.Close)
	s, err := NewS3Storage(S3Config{Bucket: "files", Endpoint: srv.URL, AccessKey: "key", Secret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const denied = `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`

// A call that the storage refuses is an error, never a file that seems kept or gone.
func TestS3Refuses(t *testing.T) {
	s, ctx := bucketAt(t, http.StatusForbidden, denied), t.Context()
	for name, call := range map[string]func() error{
		"upload":   func() error { _, err := s.Upload(ctx, "a.jpg", strings.NewReader("a"), "image/jpeg"); return err },
		"download": func() error { _, err := s.Download(ctx, "a.jpg"); return err },
		"delete":   func() error { return s.Delete(ctx, "a.jpg") },
		"list": func() error {
			files := 0
			for _, err := range s.List(ctx) {
				if err != nil {
					return err
				}
				files++
			}
			t.Errorf("a listing that was refused has %d files", files)
			return nil
		},
	} {
		if err := call(); err == nil || errors.Is(err, ErrFileNotFound) || !strings.Contains(err.Error(), "AccessDenied") {
			t.Errorf("%s: %v, want what the storage said", name, err)
		}
	}
}

func TestS3FileNotFound(t *testing.T) {
	s := bucketAt(t, http.StatusNotFound, `<Error><Code>NoSuchKey</Code></Error>`)
	if _, err := s.Download(t.Context(), "gone.jpg"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("a file that isn't there: %v", err)
	}
}

// Without a path a call would be about the bucket itself, so none is sent.
func TestS3WithoutAPath(t *testing.T) {
	s, ctx := bucketAt(t, http.StatusOK, ""), t.Context()
	for name, call := range map[string]func() error{
		"upload":   func() error { _, err := s.Upload(ctx, "", strings.NewReader("a"), "image/jpeg"); return err },
		"download": func() error { _, err := s.Download(ctx, ""); return err },
		"delete":   func() error { return s.Delete(ctx, "") },
		"get URL":  func() error { _, err := s.GetURL(ctx, ""); return err },
		"put URL":  func() error { _, err := s.PutURL(ctx, "", Put{}); return err },
	} {
		if err := call(); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewS3Storage(S3Config{}); err == nil {
		t.Error("storage without a bucket's name")
	}
}

// An upload that breaks half-way leaves no part of the file behind.
func TestLocalUploadCutOff(t *testing.T) {
	s, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cut := errors.New("the phone went away")
	body := io.MultiReader(strings.NewReader("half of it"), iotest.ErrReader(cut))
	if _, err := s.Upload(t.Context(), "proofs/a.jpg", body, "image/jpeg"); !errors.Is(err, cut) {
		t.Errorf("the upload: %v", err)
	}
	if _, err := s.Download(t.Context(), "proofs/a.jpg"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("the file, afterwards: %v", err)
	}
}

// A folder where a file should be, and a file where a folder should.
func TestLocalInTheWay(t *testing.T) {
	dir, ctx := t.TempDir(), t.Context()
	s, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(ctx, "folder/a.jpg", bytes.NewReader(nil), "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(ctx, "folder", bytes.NewReader(nil), "image/jpeg"); err == nil {
		t.Error("a file was written over a folder")
	}
	if _, err := s.Upload(ctx, "folder/a.jpg/b.jpg", bytes.NewReader(nil), "image/jpeg"); err == nil {
		t.Error("a file was written inside another")
	}
	if err := s.Delete(ctx, "folder"); err == nil || errors.Is(err, ErrFileNotFound) {
		t.Errorf("deleting a folder with files in it: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "folder", "a.jpg")); err != nil {
		t.Errorf("the file that was there: %v", err)
	}
	if _, err := NewLocalStorage(filepath.Join(dir, "folder", "a.jpg")); err == nil {
		t.Error("storage in a file")
	}
}
