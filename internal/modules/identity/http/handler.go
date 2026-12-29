// Package http is the identity module's operations of the API: signing up, in
// and out, choosing a PIN or a password, with help when it is forgotten, where
// someone is signed in, who they are, and the office's team. Each reads its
// request, calls one use case and writes the answer.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// access is how people prove who they are (app.Access).
type access interface {
	signing
	choosing
	forgetting
	confirming
	// GiveTemporary gives someone a password to sign in with once.
	GiveTemporary(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Temporary, error)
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

// team is who is in a company's office (app.Team).
type team interface {
	List(ctx context.Context, company uuid.UUID, search string) (app.TeamList, error)
	Member(ctx context.Context, company, id uuid.UUID) (identity.Account, error)
	Invite(ctx context.Context, by identity.Actor, d domain.Details) (identity.Added, error)
	Change(ctx context.Context, by identity.Actor, c app.MemberChange) (identity.Account, error)
	SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error
}

// details removes what identifies someone who left, everywhere it is kept.
type details interface {
	AnonymisePerson(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// signUp is how a company comes to use Kiflet (app.SignUp).
type signUp interface {
	Start(ctx context.Context, form domain.SignUp) (string, identity.WaitingSignUp, error)
	Waiting(ctx context.Context, token string) (identity.WaitingSignUp, error)
	Resend(ctx context.Context, token string) error
	Complete(ctx context.Context, token, code string, from identity.ClientInfo) (*identity.SignedUp, error)
}

// Handler answers the operations.
type Handler struct {
	access   access
	sessions sessions
	team     team
	details  details
	signUp   signUp
	options  api.GetSignupOptions200JSONResponse
	frame    Frame
	cookies  Cookies
	site     string
}

// Deps are what a Handler needs.
type Deps struct {
	Access   access
	Sessions sessions
	Team     team
	Details  details
	SignUp   signUp
	// Options are what the form for signing up offers.
	Options api.GetSignupOptions200JSONResponse
	Frame   Frame
	Cookies Cookies
	// Site is the address of the web app.
	Site string
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{
		access: d.Access, sessions: d.Sessions, team: d.Team, details: d.Details, signUp: d.SignUp,
		options: d.Options, frame: d.Frame, cookies: d.Cookies, site: d.Site,
	}
}

// done is the answer of what returns nothing.
var done = api.OKJSONResponse{Ok: true}
