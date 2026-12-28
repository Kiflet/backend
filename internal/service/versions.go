package service

import (
	"context"

	"github.com/kiflet/backend/internal/platform/versions"
)

// ErrVersionMismatch is a change made from a copy that is no longer
// current.
var ErrVersionMismatch = versions.ErrMismatch

type expectedVersionsKey struct{}

// ExpectVersions is ctx for a change that may go ahead only on a record at
// one of these versions: the request's If-Match (internal/platform/versions).
// Without it, any version goes.
func ExpectVersions(ctx context.Context, want versions.Expected) context.Context {
	return context.WithValue(ctx, expectedVersionsKey{}, want)
}

// CheckVersion refuses a record whose version isn't one ctx expects; a
// service calls it once it has locked the record.
func CheckVersion(ctx context.Context, version int32) error {
	want, _ := ctx.Value(expectedVersionsKey{}).(versions.Expected)
	return want.Check(version)
}
