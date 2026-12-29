package domain

import (
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestCheckReason(t *testing.T) {
	for name, c := range map[string]struct {
		status, given string
		by            Actor
		want, refused string
	}{
		"a delay's":              {StatusDelayed, " weather ", ActorDriver, "weather", ""},
		"a problem's":            {StatusIssue, "accident", ActorDispatcher, "accident", ""},
		"a delay's, of problems": {StatusDelayed, "accident", ActorDriver, "", "Choose a reason from the list."},
		"none":                   {StatusDelayed, " ", ActorDispatcher, "", "Choose a reason."},
		"none, by text":          {StatusIssue, "", ActorDriverSMS, "other", ""},
		"one that isn't needed":  {StatusArrived, "weather", ActorDriver, "", ""},
	} {
		got, err := CheckReason(c.status, c.given, c.by)
		said := ""
		if refused, ok := apperror.As(err); ok {
			said = refused.Message
		}
		if got != c.want || said != c.refused {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestKnownReason(t *testing.T) {
	for _, c := range [][3]string{
		{StatusDelayed, " weather ", "weather"}, {StatusDelayed, "accident", ""}, {StatusArrived, "weather", ""},
	} {
		if got := KnownReason(c[0], c[1]); got != c[2] {
			t.Errorf("%s for %q: %q", c[0], c[1], got)
		}
	}
}

func TestCheckCancel(t *testing.T) {
	if CheckCancelReason("duplicate") != nil || CheckCancelReason("bored") == nil || CheckCancelReason("") == nil {
		t.Error("the reasons to cancel for")
	}
	for _, c := range []struct{ status, reason, refused string }{
		{StatusAssigned, "duplicate", ""},
		{StatusInTransit, "returned_to_origin", ""},
		{StatusInTransit, "duplicate", "That reason is for a shipment that hasn't left yet."},
		{StatusPending, "returned_to_origin", "That reason is for a shipment already on the road."},
		{StatusDelivered, "other", "The shipment is already delivered."},
		{StatusCancelled, "other", "The shipment is already cancelled."},
	} {
		said := ""
		if refused, ok := apperror.As(CheckCancel(c.status, c.reason)); ok {
			said = refused.Message
		}
		if said != c.refused {
			t.Errorf("%s for %s: %q, want %q", c.status, c.reason, said, c.refused)
		}
	}
}
