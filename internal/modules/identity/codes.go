package identity

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// CodePurpose is what a code sent by SMS is for. A code works only for its own.
type CodePurpose string

// What codes are for: a driver's new PIN, an office person's new password, a
// customer's look at their loads, and the phone given at sign-up.
const (
	CodePINReset      CodePurpose = "pin_reset"
	CodePasswordReset CodePurpose = "staff_reset"
	CodeTracking      CodePurpose = "track_lookup"
	CodeSignup        CodePurpose = "signup"
)

// CodeTTL is how long a code works: a text that couldn't be sent within it
// isn't sent late.
const CodeTTL = 10 * time.Minute

// NewCode is a code to send.
type NewCode struct {
	Phone   string
	Purpose CodePurpose
	// TenantID is the company whose person it is for, if any.
	TenantID uuid.UUID
	// Words are the text around the code. Without them the code is recorded and
	// not sent: for a number with no account behind it, so that it counts
	// towards the hourly limit like any other, and the answer is the same
	// whoever holds the number.
	Words func(code string) string
}

// What is wrong with a code. The Key is of the words that customers read
// (internal/platform/text).
var (
	ErrCodeInvalid = &apperror.Error{
		Kind: apperror.KindInvalid, Field: "code", Key: "error.code_invalid",
		Message: "That code is wrong or has expired. Request a new one.",
	}
	ErrCodeTooMany = &apperror.Error{
		Kind: apperror.KindLimit, Code: "too_many_codes", Key: "error.code_too_many",
		Message: "Too many codes requested for this number. Try again in an hour.",
	}
	ErrCodeAttempts = &apperror.Error{
		Kind: apperror.KindInvalid, Field: "code", Key: "error.code_attempts",
		Message: "Too many wrong attempts. Request a new code.",
	}
	ErrCodesPaused = &apperror.Error{
		Kind: apperror.KindLimit, Code: "codes_paused", Key: "error.code_budget",
		Message: "We can't send codes right now. Please try again in a few hours.",
	}
)
