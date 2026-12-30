//go:build unix

package disk

import (
	"path/filepath"
	"testing"
)

func TestRoom(t *testing.T) {
	free, total, err := Room(t.TempDir())
	if err != nil || total == 0 || free > total {
		t.Errorf("%d free of %d, %v", free, total, err)
	}
	if _, _, err := Room(filepath.Join(t.TempDir(), "nowhere")); err == nil {
		t.Error("a folder that isn't there has room")
	}
}
