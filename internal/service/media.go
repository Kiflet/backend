package service

import (
	"context"
	"errors"
	"io"

	"github.com/kiflet/backend/pkg/storage"
)

// MediaService is the files kept of the companies' loads, for the export of a
// company's data and for what removes them.
type MediaService struct {
	*core
	store storage.Storage
}

// Delete removes files whose records have gone, passing over any already gone.
func (m *MediaService) Delete(ctx context.Context, keys ...string) {
	for _, key := range keys {
		_ = m.store.Delete(ctx, key)
	}
}

// Open streams a stored file.
func (m *MediaService) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	file, err := m.store.Download(ctx, key)
	if errors.Is(err, storage.ErrFileNotFound) {
		return nil, notFound("File not found.")
	}
	return file, err
}
