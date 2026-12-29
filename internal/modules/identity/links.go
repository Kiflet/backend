package identity

import "github.com/kiflet/backend/internal/platform/apperror"

// ErrLinkExpired is a link in an email that has expired, has been used or no
// longer counts.
var ErrLinkExpired = apperror.NotFound("This link has expired or has already been used.")

// ResetBy is how someone is sent a way to choose a new password.
type ResetBy string

// The ways: a link by email, or a code by SMS.
const (
	ResetByEmail ResetBy = "email"
	ResetBySMS   ResetBy = "sms"
)

// ResetSent is where a way to choose a new password was sent: the address or
// the number, as it is kept.
type ResetSent struct {
	By ResetBy
	To string
}

// ResetFor is whose password a link changes.
type ResetFor struct{ Name, Email string }

// Temporary is a PIN or a password to sign in with once, before choosing
// another. It is kept nowhere.
type Temporary struct {
	Value string
	// Texted says that it was sent to their phone too.
	Texted bool
}
