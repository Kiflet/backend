//go:build unix

package disk

import "syscall"

// Room is what the disk that holds a folder has free, and all that it has, in bytes.
func Room(folder string) (free, total uint64, err error) {
	var at syscall.Statfs_t
	if err := syscall.Statfs(folder, &at); err != nil {
		return 0, 0, err
	}
	block := uint64(at.Bsize) //nolint:gosec // a block's size is never negative
	return at.Bavail * block, at.Blocks * block, nil
}
