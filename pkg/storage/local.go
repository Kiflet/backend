package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// folderMode is what others may do with the folders made here: nothing.
const folderMode = 0o750

// Local keeps files in a folder.
type Local struct {
	// root opens every file, so no name, link or race can reach outside
	// the folder. It stays open for the life of the process.
	root *os.Root
}

// NewLocal makes a store in a folder (./uploads when empty), which it makes if it isn't there.
func NewLocal(folder string) (*Local, error) {
	folder, err := filepath.Abs(cmp.Or(folder, "uploads"))
	if err != nil {
		return nil, fmt.Errorf("the storage folder: %w", err)
	}
	if err := os.MkdirAll(folder, folderMode); err != nil {
		return nil, fmt.Errorf("make the storage folder: %w", err)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, fmt.Errorf("open the storage folder: %w", err)
	}
	return &Local{root: root}, nil
}

// Upload is Storage's.
func (l *Local) Upload(_ context.Context, path string, r io.Reader, _ string) (string, error) {
	name, err := nameOf(path)
	if err != nil {
		return "", err
	}
	if err := l.root.MkdirAll(filepath.Dir(name), folderMode); err != nil {
		return "", fmt.Errorf("make the file's folder: %w", err)
	}
	f, err := l.root.Create(name)
	if err != nil {
		return "", fmt.Errorf("make the file: %w", err)
	}
	// Closing a written file can fail too, when what was buffered can't be
	// written out: the file is then incomplete.
	_, err = io.Copy(f, r)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("write the file: %w", errors.Join(err, l.root.Remove(name)))
	}
	return path, nil
}

// Download is Storage's.
func (l *Local) Download(_ context.Context, path string) (io.ReadCloser, error) {
	name, err := nameOf(path)
	if err != nil {
		return nil, err
	}
	f, err := l.root.Open(name)
	if err != nil {
		return nil, missing("open the file", err)
	}
	return f, nil
}

// Delete is Storage's.
func (l *Local) Delete(_ context.Context, path string) error {
	name, err := nameOf(path)
	if err != nil {
		return err
	}
	if err := l.root.Remove(name); err != nil {
		return missing("delete the file", err)
	}
	return nil
}

// missing is ErrFileNotFound when that is what err, from doing something, says.
func missing(doing string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrFileNotFound
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// nameOf is a path as a name inside the folder: checked, cleaned and relative.
func nameOf(path string) (string, error) {
	if path == "" || strings.Contains(path, "..") {
		return "", ErrInvalidPath
	}
	return strings.TrimLeft(filepath.Clean(path), `/\`), nil
}
