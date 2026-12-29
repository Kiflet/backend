// Package http is the identity module's operations of the API: signing in and
// out, choosing a PIN or a password, with help when it is forgotten, and where
// someone is signed in. Each reads its request, calls one use case and writes
// the answer.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/platform/api"
)

// access is how people prove who they are (app.Access).
type access interface {
	signing
	choosing
	forgetting
	confirming
}

// signing in and out.
type signing interface {
	SignInStaff(ctx context.Context, d app.StaffDetails, from identity.ClientInfo) (*identity.SignedIn, error)
	SignInDriver(ctx context.Context, phone, pin string, from identity.ClientInfo) (*identity.SignedIn, error)
	SignOut(ctx context.Context, by identity.Actor, session uuid.UUID) error
}

// choosing another password or PIN, signed in.
type choosing interface {
	ChangePassword(ctx context.Context, by identity.Actor, session uuid.UUID, current, chosen string) error
	ChangePIN(ctx context.Context, by identity.Actor, current, chosen string) error
}

// forgetting a password or a PIN.
type forgetting interface {
	ForgotPassword(ctx context.Context, identifier string, from identity.ClientInfo) (identity.ResetSent, error)
	ResetFor(ctx context.Context, token string) (identity.ResetFor, error)
	ResetByLink(ctx context.Context, token, chosen string, from identity.ClientInfo) (*identity.SignedIn, error)
	ResetByCode(ctx context.Context, phone, code, chosen string, from identity.ClientInfo) (*identity.SignedIn, error)
	ForgotPIN(ctx context.Context, phone string) error
	ResetPIN(ctx context.Context, phone, code, chosen string, from identity.ClientInfo) (*identity.SignedIn, error)
}

// confirming an email address.
type confirming interface {
	ConfirmEmail(ctx context.Context, token string, from identity.ClientInfo) (string, error)
	ResendConfirmation(ctx context.Context, by identity.Actor) error
}

// sessions are where someone is signed in (app.Sessions).
type sessions interface {
	List(ctx context.Context, userID uuid.UUID) ([]identity.Session, error)
	End(ctx context.Context, userID, id uuid.UUID) error
	EndOthers(ctx context.Context, userID, keep uuid.UUID) error
}

// Handler answers the operations.
type Handler struct {
	access   access
	sessions sessions
	cookies  Cookies
}

// Deps are what a Handler needs.
type Deps struct {
	Access   access
	Sessions sessions
	Cookies  Cookies
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{access: d.Access, sessions: d.Sessions, cookies: d.Cookies}
}

// done is the answer of what returns nothing.
var done = api.OKJSONResponse{Ok: true}
