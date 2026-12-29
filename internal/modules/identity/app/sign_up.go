package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// signUpTTL is how long a sign-up waits for the code texted to its admin's
// phone.
const signUpTTL = time.Hour

// companyMaker makes a company (tenancy/app.Companies).
type companyMaker interface {
	Create(ctx context.Context, conn database.Conn, n tenancy.NewCompany) (tenancy.Company, error)
}

// billing is where a company pays for a plan.
type billing interface {
	// ChoosePlan has the caller's company pay for a plan, and is the ID of its
	// invoice.
	ChoosePlan(
		ctx context.Context, admin *identity.Principal, plan, cycle string, from identity.ClientInfo,
	) (uuid.UUID, error)
}

// SignUp is how a company comes to use Kiflet (FR-001).
type SignUp struct {
	db        db
	accounts  *Accounts
	access    *Access
	companies companyMaker
	billing   billing
	plans     domain.Plans
	log       *slog.Logger
}

// SignUpDeps are what SignUp needs.
type SignUpDeps struct {
	DB        db
	Accounts  *Accounts
	Access    *Access
	Companies companyMaker
	Billing   billing
	Plans     domain.Plans
	Log       *slog.Logger
}

// NewSignUp makes SignUp.
func NewSignUp(d SignUpDeps) *SignUp {
	return &SignUp{
		db: d.DB, accounts: d.Accounts, access: d.Access, companies: d.Companies, billing: d.Billing,
		plans: d.Plans, log: d.Log,
	}
}

// Start checks the form and texts a code to the admin's phone. The company is
// made once the code comes back (Complete): its phone is how drivers, customers
// and the platform reach it, so it must be one that they hold. The token names
// the sign-up to the browser that started it.
//
// Whether somebody has the email address or the phone number is told only then,
// to someone who holds the phone: here, anyone could find out who has an
// account.
func (s *SignUp) Start(ctx context.Context, form domain.SignUp) (string, identity.WaitingSignUp, error) {
	var none identity.WaitingSignUp
	c, err := form.Check(s.plans)
	if err != nil {
		return "", none, err
	}
	h, err := hashPassword(form.Password)
	if err != nil {
		return "", none, err
	}
	w := identity.WaitingSignUp{
		Company: c.Name, City: c.City, Admin: c.Admin.Name, Email: *c.Admin.Email, Phone: *c.Admin.Phone,
		Plan: c.Plan, Cycle: c.Cycle,
	}
	if err := s.sendCode(ctx, w.Phone); err != nil {
		return "", none, err
	}
	token := newToken()
	err = store.New(s.db).CreatePendingSignup(ctx, store.CreatePendingSignupParams{
		TokenHash: HashToken(token), Company: w.Company, City: w.City, FullName: w.Admin, Email: w.Email,
		Phone: w.Phone, PasswordHash: h, Plan: w.Plan, BillingCycle: w.Cycle,
		ExpiresAt: s.access.now().Add(signUpTTL),
	})
	if err != nil {
		return "", none, fmt.Errorf("keep a sign-up: %w", err)
	}
	return token, w, nil
}

// Waiting is the sign-up that a token names, or identity.ErrSignUpExpired.
func (s *SignUp) Waiting(ctx context.Context, token string) (identity.WaitingSignUp, error) {
	row, err := findSignUp(ctx, s.db, token)
	if err != nil {
		return identity.WaitingSignUp{}, err
	}
	return identity.WaitingSignUp{
		Company: row.Company, City: row.City, Admin: row.FullName, Email: row.Email, Phone: row.Phone,
		Plan: row.Plan, Cycle: row.BillingCycle,
	}, nil
}

// Resend texts another code for a sign-up that waits.
func (s *SignUp) Resend(ctx context.Context, token string) error {
	row, err := findSignUp(ctx, s.db, token)
	if err != nil {
		return err
	}
	return s.sendCode(ctx, row.Phone)
}

func (s *SignUp) sendCode(ctx context.Context, phone string) error {
	return s.access.codes.Send(ctx, identity.NewCode{
		Phone: phone, Purpose: identity.CodeSignup, Words: func(code string) string {
			return fmt.Sprintf("%s: your sign-up code is %s. It expires in 10 minutes. Never share it.",
				s.access.names.App, code)
		},
	})
}

// findSignUp is the sign-up that a token names, held until conn's transaction
// ends if it has one.
func findSignUp(ctx context.Context, conn database.Conn, token string) (store.PendingSignup, error) {
	row, err := store.New(conn).GetPendingSignup(ctx, HashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return row, identity.ErrSignUpExpired
	}
	if err != nil {
		return row, fmt.Errorf("find a sign-up: %w", err)
	}
	return row, nil
}
