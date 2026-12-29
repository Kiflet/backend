package identity

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	// ErrNoUser is a person who isn't there, or isn't in that company.
	ErrNoUser = apperror.NotFound("Person not found.")
	// ErrNoStaff is someone who isn't in that company's office.
	ErrNoStaff = apperror.NotFound("Staff member not found.")
	// ErrAnonymised is a person whose details were removed.
	ErrAnonymised = apperror.Conflict("This person's details were removed, so the account can't be used again. " +
		"Add them as a new person instead.")
)

// RoleDriver is a driver's role.
const RoleDriver = domain.RoleDriver

// Contact is what someone is called and how they are reached.
type Contact = domain.Contact

// Details are a person's as the office gives them, not checked yet.
type Details = domain.Details

// Account is what someone signs in with: the office's staff, a driver or the
// platform's operator.
type Account struct {
	Contact
	ID       uuid.UUID
	TenantID uuid.UUID
	// Version is raised by every change (internal/platform/versions).
	Version int32
	Role    string
	// EmailConfirmed is whether they opened the link sent to their address.
	EmailConfirmed bool
	Active         bool
	// MustChoose is set while they have a PIN or a password that they were
	// given.
	MustChoose bool
	AddedAt    time.Time
	// LastSignIn is nil for someone who never has.
	LastSignIn *time.Time
	// DetailsRemovedAt is when what identified someone who left was removed.
	DetailsRemovedAt *time.Time
}

// IsDriver reports whether it is a driver's, and not of the office.
func (a Account) IsDriver() bool { return a.Role == domain.RoleDriver }

// NewAccount is an account that the office opens for someone.
type NewAccount struct {
	Contact
	TenantID uuid.UUID
	Role     string
}

// Added is an account just opened.
type Added struct {
	Account
	Temporary
}

// WaitingSignUp is a company's sign-up that waits for the code texted to its
// admin.
type WaitingSignUp struct {
	Company string
	City    string
	Admin   string
	Email   string
	Phone   string
	Plan    string
	Cycle   string
}

// SignedUp is a company just made, with its admin signed in.
type SignedUp struct {
	*SignedIn
	// Invoice is the first one, when they chose a plan to pay for.
	Invoice *uuid.UUID
}

// ErrSignUpExpired is a sign-up that has expired or is complete.
var ErrSignUpExpired = apperror.NotFound("This sign-up has expired or is already complete. " +
	"If you finished it, sign in; otherwise fill in the form again.")
