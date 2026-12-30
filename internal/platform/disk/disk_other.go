//go:build !unix

package disk

import "errors"

// Room isn't measured off Unix.
func Room(string) (free, total uint64, err error) {
	return 0, 0, errors.New("a disk's room is only measured on Unix")
}
