//go:build !linux

package database

import "time"

// Only Linux, where the app is deployed, has the limit.
func setUserTimeout(uintptr, time.Duration) error { return nil }
