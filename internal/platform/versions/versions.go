// Package versions is how a change says which copy of a record it was made
// from (docs/architecture.md, section 11, "Conventions"). A record a person
// edits carries a version, which the database raises with every change. The
// API gives it as the record's ETag; a client that sends it back as If-Match
// changes the record only if no one has since.
package versions

import (
	"slices"
	"strconv"
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// ErrMismatch is a change made from a copy that is no longer current.
var ErrMismatch = &apperror.Error{
	Kind:    apperror.KindPrecondition,
	Message: "This has changed since you read it. Read it again, then make your change.",
}

// Tag is a record's version as its ETag.
func Tag(version int32) string { return `"` + strconv.FormatInt(int64(version), 10) + `"` }

// Expected are the versions of a record a change may go ahead on. Nil is any
// version; an empty list is none.
type Expected []int32

// Parse reads an If-Match header. Without one, or with "*", any version goes.
// Only strong tags match (RFC 9110, 13.1.1), and every ETag of the API is
// strong; a header naming none of them matches no version.
func Parse(ifMatch string) Expected {
	ifMatch = strings.TrimSpace(ifMatch)
	if ifMatch == "" || ifMatch == "*" {
		return nil
	}
	out := Expected{}
	for tag := range strings.SplitSeq(ifMatch, ",") {
		tag = strings.TrimSpace(tag)
		if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
			continue
		}
		if n, err := strconv.ParseInt(tag[1:len(tag)-1], 10, 32); err == nil {
			out = append(out, int32(n))
		}
	}
	return out
}

// Check refuses a record at another version. It is called once the record is
// locked, so that no change can come between the check and the write.
func (e Expected) Check(version int32) error {
	if e != nil && !slices.Contains(e, version) {
		return ErrMismatch
	}
	return nil
}
