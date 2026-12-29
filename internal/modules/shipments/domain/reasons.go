package domain

import (
	"slices"
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// reasonOther is the reason that the note tells.
const reasonOther = "other"

// CheckReason is the reason that a load keeps for a status: empty for one that
// needs none. It refuses one that isn't in the status's list, or is missing. A
// text has only the driver's own words, so that one sent by SMS may do without.
func CheckReason(status, given string, by Actor) (string, error) {
	reasons, reason := ReasonsFor(status), strings.TrimSpace(given)
	switch {
	case reasons == nil:
		return "", nil
	case reason == "" && by == ActorDriverSMS:
		return reasonOther, nil
	case reason == "":
		return "", apperror.Invalid("reason", "Choose a reason.")
	case !slices.Contains(reasons, reason):
		return "", ErrUnlistedReason
	default:
		return reason, nil
	}
}

// ErrUnlistedReason refuses a reason that isn't one of its status's.
var ErrUnlistedReason = apperror.Invalid("reason", "Choose a reason from the list.")

// KnownReason is a reason if it is one of its status's, and empty if it isn't.
func KnownReason(status, given string) string {
	reason := strings.TrimSpace(given)
	if !slices.Contains(ReasonsFor(status), reason) {
		return ""
	}
	return reason
}

// CheckCancelReason refuses a reason that no load is cancelled for.
func CheckCancelReason(reason string) error {
	if !slices.Contains(CancelReasons, reason) {
		return apperror.Invalid("reason", "Choose why the shipment is cancelled.")
	}
	return nil
}

// CheckCancel refuses to cancel a load that is finished, or for a reason that
// loads in its status don't have.
func CheckCancel(status, reason string) error {
	switch {
	case !CanCancel(status):
		return apperror.Conflict("The shipment is already " + strings.ToLower(StatusLabel(status)) + ".")
	case slices.Contains(CancelReasonsFor(status), reason):
		return nil
	case IsOnRoad(status):
		return apperror.Invalid("reason", "That reason is for a shipment that hasn't left yet.")
	default:
		return apperror.Invalid("reason", "That reason is for a shipment already on the road.")
	}
}
