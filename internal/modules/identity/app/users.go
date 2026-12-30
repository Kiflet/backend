package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// mostStaff is the most people of an office that are listed.
const mostStaff = 500

// Users is what the rest of the app reads of people, each call on the
// connection it is given: a transaction, or the pool.
type Users struct{ db database.Conn }

// NewUsers makes Users, which reads through conn when a call has no connection
// of its own.
func NewUsers(conn database.Conn) Users { return Users{db: conn} }

// Get is one of a company's people, or identity.ErrNoUser.
func (Users) Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	return personByID(ctx, conn, tenantID, id)
}

// Account is Get for what someone signs in with.
func (Users) Account(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.Account, error) {
	u, err := personByID(ctx, conn, tenantID, id)
	if err != nil {
		return identity.Account{}, err
	}
	return accountOf(u), nil
}

// ByPhone is whose phone number it is, in any company, or identity.ErrNoUser.
func (Users) ByPhone(ctx context.Context, conn database.Conn, phone string) (identity.User, error) {
	return personByPhone(ctx, conn, phone)
}

// Staff are a company's office accounts, active first, then by name.
func (Users) Staff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]identity.User, error) {
	return staff(ctx, conn, tenantID)
}

// CountStaff is how many people a company's office has or had.
func (Users) CountStaff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error) {
	return store.New(conn).CountStaffByTenant(ctx, tenantID)
}

// CountDrivers is how many active drivers a company has, which its plan
// limits.
func (Users) CountDrivers(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error) {
	return store.New(conn).CountActiveDriversByTenant(ctx, tenantID)
}

// Names are people's names by ID, from every company: for the platform's
// operator only, which the caller checks.
func (u Users) Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := store.New(u.db).UserNamesByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read people's names: %w", err)
	}
	out := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.FullName
	}
	return out, nil
}

// People are a company's own people by ID, with their roles. One of another
// company, or deleted since, is missing.
func (u Users) People(
	ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID,
) (map[uuid.UUID]identity.Person, error) {
	rows, err := store.New(u.db).CompanyPeopleByIDs(ctx, store.CompanyPeopleByIDsParams{TenantID: tenantID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("read a company's people: %w", err)
	}
	out := make(map[uuid.UUID]identity.Person, len(rows))
	for _, r := range rows {
		out[r.ID] = identity.Person{Name: r.FullName, Role: r.Role}
	}
	return out, nil
}

// Forget removes what identifies someone who has left, whom the caller has found inactive and
// still named; name is what they are called from then on.
func (Users) Forget(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, name string) error {
	n, err := store.New(conn).ForgetUser(ctx, store.ForgetUserParams{FullName: name, ID: id, TenantID: tenantID})
	if err != nil {
		return fmt.Errorf("remove someone's details: %w", err)
	}
	if n == 0 {
		return identity.ErrNoUser
	}
	return nil
}

// SetPassword and SetPIN keep the hash of the one that each of the demo's
// people signs in with.
func (Users) SetPassword(ctx context.Context, conn database.Conn, id uuid.UUID, hash string) error {
	return setPassword(ctx, conn, id, hash, false)
}

// SetPIN is SetPassword for a driver.
func (Users) SetPIN(ctx context.Context, conn database.Conn, id uuid.UUID, hash string) error {
	return setPIN(ctx, conn, id, hash, false)
}

func staff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]store.User, error) {
	rows, err := store.New(conn).ListUsersByTenant(ctx, store.ListUsersByTenantParams{
		TenantID: tenantID, Limit: mostStaff,
	})
	if err != nil {
		return nil, fmt.Errorf("list a company's staff: %w", err)
	}
	return rows, nil
}
