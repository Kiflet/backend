package identity

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// User is a person with an account: office staff, a driver or the
// platform's operator. Its driver profile columns (VehicleID,
// LicenceExpiresOn, the app settings) are the fleet module's.
type User = store.User

// IsDriver reports whether u is a driver, and not of the office.
func IsDriver(u User) bool { return u.Role == domain.RoleDriver }

// ErrNoUser is a person who isn't there, or isn't in that company.
var ErrNoUser = apperror.NotFound("Person not found.")

// ErrAnonymised is a person whose details were removed.
var ErrAnonymised = apperror.Conflict("This person's details were removed, so the account can't be used again. " +
	"Add them as a new person instead.")

// Person is who someone is in their company.
type Person struct {
	Name string
	Role string
}

// IsDriver reports whether they are a driver, and not of the office.
func (p Person) IsDriver() bool { return p.Role == domain.RoleDriver }

// NewUser is an account to create. Errors from a phone or email already in
// use are the database's unique violations (users_phone_key,
// users_email_key), for the caller to word.
type NewUser struct {
	TenantID     uuid.UUID
	Role         string
	FullName     string
	Phone        *string
	Email        *string
	PasswordHash *string
	PinHash      *string
	// PasswordResetRequired makes the person choose their own password or
	// PIN when they first sign in.
	PasswordResetRequired bool
	// VehicleID is a driver's vehicle, until fleet moves.
	VehicleID *uuid.UUID
}

// Profile is what a person's details form changes. A new email address has
// to be confirmed again.
type Profile struct {
	ID       uuid.UUID
	TenantID uuid.UUID
	FullName string
	Phone    *string
	Email    *string
}

// Users is what other modules may call of the people. A write within
// another module's transaction takes it as conn; so does a read that must
// see what the transaction wrote.
type Users interface {
	// Get, ByPhone and ByEmail find a person; one not there is ErrNoUser.
	// Get finds them only in their own company.
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (User, error)
	// GetForUpdate is Get, held until the transaction (conn) ends: what an
	// edit starts from.
	GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (User, error)
	ByPhone(ctx context.Context, conn database.Conn, phone string) (User, error)
	ByEmail(ctx context.Context, conn database.Conn, email string) (User, error)
	// Staff is a company's office accounts, active first, at most 500.
	Staff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]User, error)
	CountStaff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
	// CountDrivers counts a company's active drivers, which its plan
	// limits.
	CountDrivers(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
	// Names are people's names by ID, from every company: for the
	// platform's operator only, which the caller checks.
	Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
	// People are a company's own people by ID, with their roles. One of
	// another company, or deleted since, is missing.
	People(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]Person, error)

	Create(ctx context.Context, conn database.Conn, u NewUser) (User, error)
	UpdateProfile(ctx context.Context, conn database.Conn, p Profile) (User, error)
	// SetRole changes a staff member's role; a driver's stays.
	SetRole(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, role string) error
	SetActive(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, active bool) error

	// VerifyEmail confirms a person's address, if it is still theirs and
	// not yet confirmed, and says whether it did.
	VerifyEmail(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, email string) (bool, error)
}
