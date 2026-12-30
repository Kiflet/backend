package domain

import (
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestRefusalOf(t *testing.T) {
	for name, c := range map[string]struct {
		kind  apperror.Kind
		code  string
		want  string
		again bool
	}{
		"a move that the load's state doesn't allow": {apperror.KindConflict, "", RefusedStale, false},
		"another code than ours":                     {apperror.KindConflict, "overtaken", RefusedStale, false},
		"one of ours is kept":                        {apperror.KindConflict, RefusedCancelled, RefusedCancelled, false},
		"whatever its kind":                          {apperror.KindForbidden, RefusedReassigned, RefusedReassigned, false},
		"a load that isn't theirs":                   {apperror.KindForbidden, "", RefusedNotFound, false},
		"or isn't there":                             {apperror.KindNotFound, "", RefusedNotFound, false},
		"bad input":                                  {apperror.KindInvalid, "", RefusedInvalid, false},
		"held for the office":                        {apperror.KindConflict, RefusedHeld, RefusedHeld, false},
		// Not yet, rather than never.
		"files that haven't come": {apperror.KindConflict, RefusedFilesMissing, RefusedFilesMissing, true},
	} {
		got := RefusalOf(&apperror.Error{Kind: c.kind, Code: c.code, Message: "What happened."})
		if want := (Refusal{Code: c.want, Message: "What happened.", TryAgain: c.again}); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

func TestOutcome(t *testing.T) {
	for want, r := range map[string]Result{"applied": {}, "retry": {Refused: &Fault}, "refused": {Refused: &Unkeepable}} {
		if got := r.Outcome(); got != want {
			t.Errorf("%+v is %s, want %s", r, got, want)
		}
	}
}
