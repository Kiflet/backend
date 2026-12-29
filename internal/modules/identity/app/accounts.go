package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// uniqueViolation is Postgres's code for a value that has to be one row's.
const uniqueViolation = "23505"

// Accounts are people's accounts as they are opened and changed, each step in
// the transaction of whoever takes it: Team and SignUp here, and what the
// office does about its drivers.
type Accounts struct {
	db     db
	access *Access
}

// NewAccounts makes Accounts. db is read when a transaction has failed.
func NewAccounts(db db, access *Access) *Accounts { return &Accounts{db: db, access: access} }

// Open opens an account for someone, with a PIN (for a driver) or a password to
// sign in with once, before choosing their own. Whoever opens it passes that
// on: it isn't shown again.
func (a *Accounts) Open(ctx context.Context, tx *database.Tx, n identity.NewAccount) (identity.Added, error) {
	row := store.CreateUserParams{
		TenantID: n.TenantID, Role: n.Role, FullName: n.Name, Phone: n.Phone, Email: n.Email,
		PasswordResetRequired: true, VehicleID: n.VehicleID,
	}
	var given, h string
	var err error
	if n.Role == domain.RoleDriver {
		given = TemporaryPIN()
		h, err = hashPIN(given)
		row.PinHash = &h
	} else {
		given = TemporaryPassword()
		h, err = hashPassword(given)
		row.PasswordHash = &h
	}
	if err != nil {
		return identity.Added{}, err
	}
	account, err := a.create(ctx, tx, row)
	if err != nil {
		return identity.Added{}, err
	}
	return identity.Added{Account: account, Temporary: identity.Temporary{Value: given}}, nil
}

func (a *Accounts) create(
	ctx context.Context, tx *database.Tx, row store.CreateUserParams,
) (identity.Account, error) {
	u, err := store.New(tx).CreateUser(ctx, row)
	if err != nil {
		return identity.Account{}, a.taken(ctx, row.TenantID, identity.Contact{Phone: row.Phone, Email: row.Email},
			fmt.Errorf("open an account: %w", err))
	}
	return accountOf(u), nil
}

// Hold is one of a company's people about to be changed, held until the
// transaction ends, or identity.ErrNoUser.
func (a *Accounts) Hold(ctx context.Context, tx *database.Tx, company, id uuid.UUID) (identity.Account, error) {
	u, err := store.New(tx).GetUserForUpdate(ctx, store.GetUserForUpdateParams{ID: id, TenantID: company})
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.Account{}, identity.ErrNoUser
	}
	if err != nil {
		return identity.Account{}, fmt.Errorf("hold a person: %w", err)
	}
	return accountOf(u), nil
}

// Save changes what someone is called and how they are reached. A new email
// address has to be confirmed: they are sent a link to it.
func (a *Accounts) Save(
	ctx context.Context, tx *database.Tx, was identity.Account, now identity.Contact,
) (identity.Account, error) {
	u, err := store.New(tx).UpdateUserProfile(ctx, store.UpdateUserProfileParams{
		ID: was.ID, TenantID: was.TenantID, FullName: now.Name, Phone: now.Phone, Email: now.Email,
	})
	if err != nil {
		return identity.Account{}, a.taken(ctx, was.TenantID, now, fmt.Errorf("change a person's details: %w", err))
	}
	is := accountOf(u)
	if is.Email == nil || is.EmailConfirmed || was.Email != nil && *was.Email == *is.Email {
		return is, nil
	}
	company, err := a.access.companies.Get(ctx, tx, was.TenantID)
	if err != nil {
		return identity.Account{}, err
	}
	why := fmt.Sprintf("Your %s account at %s now uses this email address.", a.access.names.App, company.Name)
	return is, a.access.askToConfirm(ctx, tx, is, why)
}

// SetActive lets someone sign in, or no longer: then they are signed out
// everywhere at once.
func (a *Accounts) SetActive(ctx context.Context, tx *database.Tx, company, id uuid.UUID, active bool) error {
	err := store.New(tx).SetUserActive(ctx, store.SetUserActiveParams{ID: id, TenantID: company, IsActive: active})
	if err != nil {
		return fmt.Errorf("activate or deactivate a person: %w", err)
	}
	if active {
		return nil
	}
	return a.access.sessions.EndAll(ctx, tx, id)
}

// taken words the refusal of a phone number or an email address that somebody
// has. When their account is at another company it says so, without naming it:
// looking for it in this company's own list would never find it. It is read
// outside the transaction, which the refusal has ended.
func (a *Accounts) taken(ctx context.Context, company uuid.UUID, c identity.Contact, err error) error {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pg.Code != uniqueViolation {
		return err
	}
	field, what := "phone", "phone number"
	var holder store.User
	unknown := error(identity.ErrNoUser)
	if strings.Contains(pg.ConstraintName, "email") {
		field, what = "email", "email address"
		if c.Email != nil {
			holder, unknown = personByEmail(ctx, a.db, *c.Email)
		}
	} else if c.Phone != nil {
		holder, unknown = personByPhone(ctx, a.db, *c.Phone)
	}
	if unknown == nil && holder.TenantID != company {
		return apperror.Invalid(field, fmt.Sprintf(
			"This %s is already used by an account at another company on %s. "+
				"A %s can belong to only one account, so use a different one.", what, a.access.names.App, what))
	}
	return apperror.Invalid(field, "Someone is already registered with this "+what+".")
}

// accountOf is a stored person's account.
func accountOf(u store.User) identity.Account {
	return identity.Account{
		Contact: identity.Contact{Name: u.FullName, Phone: u.Phone, Email: u.Email},
		ID:      u.ID, TenantID: u.TenantID, Version: u.Version, Role: u.Role,
		EmailConfirmed: u.EmailVerifiedAt != nil, Active: u.IsActive, MustChoose: u.PasswordResetRequired,
		AddedAt: u.CreatedAt, LastSignIn: u.LastLoginAt, DetailsRemovedAt: u.AnonymisedAt,
	}
}
