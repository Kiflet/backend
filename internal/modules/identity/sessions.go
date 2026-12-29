package identity

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// SessionKind is what a session is of.
type SessionKind string

// The driver app's sessions carry a token in a header, and the dashboard's one
// in a cookie. Neither opens the other.
const (
	SessionAPI SessionKind = "api"
	SessionWeb SessionKind = "web"
)

// Session is a signed-in phone or browser.
type Session struct {
	ID        uuid.UUID
	UserAgent string
	IP        string
	CreatedAt time.Time
	// LastSeen is nil for a session not used since it began.
	LastSeen *time.Time
}

// NewSession is a session to start.
type NewSession struct {
	UserID, TenantID uuid.UUID
	Kind             SessionKind
	// Remember keeps a browser signed in for thirty days.
	Remember bool
	From     ClientInfo
}

// SignedIn is a session that has just begun.
type SignedIn struct {
	// Token opens it. Only its hash is kept.
	Token     string
	ExpiresAt time.Time
	Principal *Principal
}

// What is wrong with signing in, or with a session.
var (
	ErrWrongDetails = &apperror.Error{Kind: apperror.KindUnauthorized, Message: "Incorrect login details."}
	ErrLocked       = &apperror.Error{
		Kind: apperror.KindForbidden, Code: "account_locked",
		Message: "Too many failed attempts. The account is locked for 15 minutes.",
	}
	ErrDeactivated = &apperror.Error{
		Kind: apperror.KindForbidden, Code: "account_inactive",
		Message: "This account has been deactivated. Contact your administrator.",
	}
	// ErrWrongApp and ErrOfficeAccount are for someone whose PIN or password
	// was right, but who signs in elsewhere.
	ErrWrongApp = &apperror.Error{
		Kind: apperror.KindForbidden, Code: "wrong_app", Message: "Drivers sign in through the driver app.",
	}
	ErrOfficeAccount = &apperror.Error{
		Kind:    apperror.KindUnauthorized,
		Message: "This number belongs to an office account. Sign in to the dashboard instead.",
	}
	ErrSessionEnded = &apperror.Error{
		Kind: apperror.KindUnauthorized, Message: "Your session has ended. Please sign in again.",
	}
	ErrSessionIdle = &apperror.Error{
		Kind: apperror.KindUnauthorized, Message: "You were signed out after 8 hours without activity.",
	}
)

// Suspended is the error for a suspended company's people: they can't sign in
// to ask on the Help page, so it says where to write.
func Suspended(supportEmail string) error {
	return &apperror.Error{
		Kind: apperror.KindForbidden, Code: "tenant_suspended",
		Message: "This company account is suspended. Write to " + supportEmail + " to have it restored.",
	}
}
