// Package storage keeps the files people send, pictures of deliveries and documents: in an S3
// bucket (Garage), or in a folder in development.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

var (
	// ErrFileNotFound is a file that isn't kept, or no longer.
	ErrFileNotFound = errors.New("file not found")
	// ErrInvalidPath is a path that can't be a file's.
	ErrInvalidPath = errors.New("invalid file path")
)

// Storage keeps files, each under a path such as tenant/load/photo.jpg.
type Storage interface {
	// Upload keeps what r holds, in place of what was there, and returns the path to ask
	// for it by.
	Upload(ctx context.Context, path string, r io.Reader, contentType string) (string, error)
	Download(ctx context.Context, path string) (io.ReadCloser, error)
	Delete(ctx context.Context, path string) error
}

// Presigner is a store a client can upload to directly, by a presigned
// URL, without the bytes passing through the app.
type Presigner interface {
	PutURL(ctx context.Context, path string, p Put) (string, error)
}

// Put is what a presigned upload must send.
type Put struct {
	ContentType string
	// MD5 is the file's digest, which storage checks.
	MD5 []byte
	// Expires is how long the URL works; 15 minutes when zero.
	Expires time.Duration
}

// Config selects and configures a store.
type Config struct {
	// Type is "s3" or "local".
	Type string
	// Folder is where a local store keeps its files.
	Folder string
	S3     S3Config
}

// New returns the configured store.
func New(cfg Config) (Storage, error) {
	switch cfg.Type {
	case "local", "":
		return NewLocal(cfg.Folder)
	case "s3":
		return NewS3(cfg.S3)
	default:
		return nil, fmt.Errorf("unknown storage: %s", cfg.Type)
	}
}
