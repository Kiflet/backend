package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Complete makes the company of a sign-up whose code came back, on a free
// trial, with its first admin, who is sent a link to confirm their address and
// is signed in. One that chose a plan gets its first invoice too: the plan
// starts when the trial ends or, if paid later, once it is paid.
func (s *SignUp) Complete(
	ctx context.Context, token, code string, from identity.ClientInfo,
) (*identity.SignedUp, error) {
	var admin identity.Account
	var plan, cycle string
	err := s.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		// Held, so that the same code sent twice waits for the first and then
		// finds the sign-up complete.
		row, err := findSignUp(ctx, tx, token)
		if err != nil {
			return err
		}
		if err := s.useCode(ctx, tx, row.Phone, code); err != nil {
			return err
		}
		if err := nobodyElse(ctx, tx, row.Email, row.Phone); err != nil {
			return err
		}
		c := domain.NewCompany{
			Name: row.Company, City: row.City,
			Admin: identity.Contact{Name: row.FullName, Phone: &row.Phone, Email: &row.Email},
		}
		if admin, err = s.makeCompany(ctx, tx, c, row.PasswordHash, from); err != nil {
			return err
		}
		welcome := fmt.Sprintf("Welcome to %s. %s is set up, with a free trial for the next %d days.",
			s.access.names.App, c.Name, s.plans.TrialDays)
		if err := s.access.askToConfirm(ctx, tx, admin, welcome); err != nil {
			return err
		}
		plan, cycle = row.Plan, row.BillingCycle
		if err := store.New(tx).DeletePendingSignup(ctx, row.ID); err != nil {
			return fmt.Errorf("remove a complete sign-up: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	in, err := s.signIn(ctx, admin, from)
	if err != nil {
		return nil, err
	}
	out := &identity.SignedUp{SignedIn: in}
	if plan != "" && plan != s.plans.Trial {
		// The company is there whatever happens here: a failure leaves it on
		// the trial, from which the plan can be chosen again.
		invoice, err := s.billing.ChoosePlan(ctx, in.Principal, plan, cycle, from)
		if err != nil {
			s.log.ErrorContext(ctx, "plan chosen at sign-up", logger.Err(err), slog.String("plan", plan))
			return out, nil
		}
		out.Invoice = &invoice
	}
	return out, nil
}

// useCode checks the code and uses it up. The try counts whatever happens next,
// but the code is used up only with the company: if making it fails, the same
// code can be entered again.
func (s *SignUp) useCode(ctx context.Context, tx *database.Tx, phone, code string) error {
	id, err := s.access.codes.Verify(ctx, phone, identity.CodeSignup, strings.TrimSpace(code))
	if err != nil {
		return err
	}
	return s.access.codes.Consume(ctx, tx, id)
}

// nobodyElse refuses a sign-up whose email address or phone number somebody
// signs in with. The page it is told on has neither, so it names no field.
func nobodyElse(ctx context.Context, tx *database.Tx, email, phone string) error {
	_, err := personByEmail(ctx, tx, email)
	if err == nil {
		return apperror.Invalid("", "Someone is already registered with this email address. "+
			"Sign in, or reset your password from the sign-in page. "+
			"To register another company, start again with a different address.")
	}
	if !errors.Is(err, identity.ErrNoUser) {
		return err
	}
	_, err = personByPhone(ctx, tx, phone)
	if err == nil {
		return apperror.Invalid("", "Someone is already registered with this phone number. "+
			"Sign in, or start again with a different number.")
	}
	if !errors.Is(err, identity.ErrNoUser) {
		return err
	}
	return nil
}

// Register makes a company whose admin's phone and email address were checked
// some other way: the demo's, and the platform operator's own.
func (s *SignUp) Register(
	ctx context.Context, form domain.SignUp, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	c, err := form.Check(s.plans)
	if err != nil {
		return nil, err
	}
	h, err := hashPassword(form.Password)
	if err != nil {
		return nil, err
	}
	var admin identity.Account
	err = s.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if admin, err = s.makeCompany(ctx, tx, c, h, from); err != nil {
			return err
		}
		_, err := store.New(tx).SetEmailVerified(ctx, store.SetEmailVerifiedParams{
			ID: admin.ID, TenantID: admin.TenantID, Email: admin.Email,
		})
		if err != nil {
			return fmt.Errorf("confirm an address: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.signIn(ctx, admin, from)
}

// makeCompany makes a company on a free trial, and its first admin.
func (s *SignUp) makeCompany(
	ctx context.Context, tx *database.Tx, c domain.NewCompany, passwordHash string, from identity.ClientInfo,
) (identity.Account, error) {
	company, err := s.companies.Create(ctx, tx, tenancy.NewCompany{
		Name: c.Name, City: c.City, ContactPhone: *c.Admin.Phone, ContactEmail: *c.Admin.Email,
		Plan: s.plans.Trial, MaxDrivers: s.plans.TrialDrivers,
		TrialEndsAt: s.access.now().Add(time.Duration(s.plans.TrialDays) * 24 * time.Hour),
	})
	if err != nil {
		return identity.Account{}, err
	}
	admin, err := s.accounts.create(ctx, tx, store.CreateUserParams{
		TenantID: company.ID, Role: domain.RoleAdmin, FullName: c.Admin.Name,
		Phone: c.Admin.Phone, Email: c.Admin.Email, PasswordHash: &passwordHash,
	})
	if err != nil {
		return identity.Account{}, err
	}
	s.access.audit.Write(ctx, tx, audit.Entry{
		Action: "company_signup", EntityType: audit.OnCompany, EntityID: company.ID,
		NewValue: map[string]string{"name": c.Name},
	}.By(identity.Actor{UserID: admin.ID, TenantID: company.ID, IP: from.IP, UserAgent: from.UserAgent}))
	return admin, nil
}

// signIn signs a new company's admin in to the dashboard.
func (s *SignUp) signIn(
	ctx context.Context, admin identity.Account, from identity.ClientInfo,
) (*identity.SignedIn, error) {
	return s.access.sessions.Start(ctx, s.db, identity.NewSession{
		UserID: admin.ID, TenantID: admin.TenantID, Kind: identity.SessionWeb, From: from,
	})
}
