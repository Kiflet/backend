package service

import (
	"errors"
	"testing"

	"github.com/kiflet/backend/internal/modules/shipments"
)

// Each refused item carries one of the sync's stable codes; only a fault on
// our side is retried.
func TestSyncResultClassification(t *testing.T) {
	base := SyncResult{ClientID: "c1", Kind: "status", OK: true}
	if r := resultFor(base, nil); !r.OK || r.Retry {
		t.Errorf("success: %+v", r)
	}
	for _, c := range []struct {
		err  error
		code string
	}{
		{shipments.ErrOvertaken, "stale"},
		{conflict("Can't go from delivered to in transit."), "stale"},
		{&Error{Kind: KindConflict, Code: "cancelled", Message: "The office cancelled this shipment."}, "cancelled"},
		{&Error{Kind: KindForbidden, Code: "reassigned", Message: "This shipment is not assigned to you."}, "reassigned"},
		{&Error{Kind: KindForbidden, Code: "not_found", Message: "This shipment is not assigned to you."}, "not_found"},
		{forbidden("Not this one."), "not_found"},
		{notFound("Shipment not found."), "not_found"},
		{&Error{Kind: KindConflict, Code: "held_for_review", Message: "Kept, for the office to review."}, "held_for_review"},
		{invalid("reason", "Choose a reason."), "invalid"},
	} {
		r := resultFor(base, c.err)
		if r.OK || r.Retry || r.Code != c.code || r.Message == "" {
			t.Errorf("%v: %+v, want %s", c.err, r, c.code)
		}
	}
	if r := resultFor(base, errors.New("connection reset")); r.OK || !r.Retry || r.Code != "server_error" {
		t.Errorf("internal error should be retried: %+v", r)
	}
	// Files not in storage yet: not now, rather than never.
	missing := &Error{Kind: KindConflict, Code: "files_missing", Message: "The photos haven't reached the server yet."}
	if r := resultFor(base, missing); r.OK || !r.Retry || r.Code != "files_missing" {
		t.Errorf("files missing should be retried: %+v", r)
	}
}
