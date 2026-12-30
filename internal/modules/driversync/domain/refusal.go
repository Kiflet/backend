package domain

import (
	"slices"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Why an item that a driver's phone sent is refused: the stable codes that the app
// chooses its words by (docs/architecture.md, section 11, "Refused items"). The words of
// each are in internal/platform/text.
const (
	RefusedCancelled   = "cancelled"
	RefusedReassigned  = "reassigned"
	RefusedStale       = "stale"
	RefusedHeld        = "held_for_review"
	RefusedNotFound    = "not_found"
	RefusedInvalid     = "invalid"
	RefusedServerError = "server_error"
	// RefusedFilesMissing is a delivery naming files that aren't in storage yet: it is
	// tried again, once the app has sent them.
	RefusedFilesMissing = "files_missing"
)

// Refusals lists them.
var Refusals = []string{
	RefusedCancelled, RefusedReassigned, RefusedStale, RefusedHeld, RefusedNotFound, RefusedInvalid,
	RefusedServerError, RefusedFilesMissing,
}

// Refusal is why an item wasn't kept. One to try again stays on the phone for the next
// sync; any other leaves its queue.
type Refusal struct {
	Code     string
	Message  string
	TryAgain bool
}

var (
	// Fault is something wrong on our side.
	Fault = Refusal{
		Code: RefusedServerError, Message: "The server couldn't save this. It will be retried.", TryAgain: true,
	}
	// Unkeepable is an item with a text that Postgres can't keep.
	Unkeepable = Refusal{Code: RefusedInvalid, Message: "This has a character that can't be kept."}
)

// RefusalOf is the refusal that an error for a person means. One that names a code of ours
// keeps it. Otherwise a load that is missing or isn't theirs is not found, a move that the
// load's state no longer allows (the office changed it meanwhile) is out of date, and any
// other bad input is invalid.
func RefusalOf(e *apperror.Error) Refusal {
	r := Refusal{Code: RefusedInvalid, Message: e.Message}
	switch {
	case slices.Contains(Refusals, e.Code):
		// Not yet, rather than not at all.
		r.Code, r.TryAgain = e.Code, e.Code == RefusedFilesMissing
	case e.Kind == apperror.KindConflict:
		r.Code = RefusedStale
	case e.Kind == apperror.KindNotFound, e.Kind == apperror.KindForbidden:
		r.Code = RefusedNotFound
	}
	return r
}
