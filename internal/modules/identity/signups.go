package identity

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// PendingSignup is a sign-up waiting for its code.
type PendingSignup = store.PendingSignup

// NewSignup is a sign-up to hold until its code comes back.
type NewSignup struct {
	Company      string
	City         string
	FullName     string
	Email        string
	Phone        string
	PasswordHash string
	Plan         string
	BillingCycle string
	Expires      time.Time
}

// ErrSignupExpired is a sign-up that has expired or is complete.
var ErrSignupExpired = &apperror.Error{Kind: apperror.KindNotFound, Message: "This sign-up has expired or is already complete. If you finished it, sign in; otherwise fill in the form again."}

// Signups are sign-ups waiting for their SMS code.
type Signups interface {
	// Hold keeps a sign-up and returns the token that names it to the
	// browser that started it.
	Hold(ctx context.Context, s NewSignup) (token string, err error)
	// Find is the sign-up a token names, locked in conn's transaction if
	// it has one; one gone or expired is ErrSignupExpired.
	Find(ctx context.Context, conn database.Conn, token string) (PendingSignup, error)
	// Done removes a sign-up once its company exists.
	Done(ctx context.Context, conn database.Conn, id uuid.UUID) error
	// DeleteExpired removes sign-ups expired before a time.
	DeleteExpired(ctx context.Context, before time.Time) error
}
