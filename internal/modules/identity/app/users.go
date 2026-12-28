package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Users is identity.Users on Postgres.
type Users struct{ q *store.Queries }

var _ identity.Users = Users{}

// NewUsers is the people, read through conn (the pool) when a call has no
// connection of its own.
func NewUsers(conn database.Conn) Users { return Users{q: store.New(conn)} }

func found(u identity.User, err error) (identity.User, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return u, identity.ErrNoUser
	}
	return u, err
}

func (Users) Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	return found(store.New(conn).GetUserByID(ctx, store.GetUserByIDParams{ID: id, TenantID: tenantID}))
}

func (Users) GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	return found(store.New(conn).GetUserForUpdate(ctx, store.GetUserForUpdateParams{ID: id, TenantID: tenantID}))
}

// ByPhone and ByEmail look past the company whose work it is: a phone number
// or an address is one account's among every company's.
func (Users) ByPhone(ctx context.Context, conn database.Conn, phone string) (identity.User, error) {
	ctx = database.ForEveryCompany(ctx)
	return found(store.New(conn).GetUserByPhone(ctx, &phone))
}

func (Users) ByEmail(ctx context.Context, conn database.Conn, email string) (identity.User, error) {
	ctx = database.ForEveryCompany(ctx)
	return found(store.New(conn).GetUserByEmail(ctx, email))
}

func (Users) Staff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]identity.User, error) {
	return store.New(conn).ListUsersByTenant(ctx, store.ListUsersByTenantParams{TenantID: tenantID, Limit: 500})
}

func (Users) CountStaff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error) {
	return store.New(conn).CountStaffByTenant(ctx, tenantID)
}

func (Users) CountDrivers(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error) {
	return store.New(conn).CountActiveDriversByTenant(ctx, tenantID)
}

func (u Users) Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := u.q.UserNamesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.FullName
	}
	return out, nil
}

func (u Users) People(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]identity.Person, error) {
	rows, err := u.q.CompanyPeopleByIDs(ctx, store.CompanyPeopleByIDsParams{TenantID: tenantID, Ids: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]identity.Person, len(rows))
	for _, r := range rows {
		out[r.ID] = identity.Person{Name: r.FullName, Role: r.Role}
	}
	return out, nil
}

func (Users) Create(ctx context.Context, conn database.Conn, n identity.NewUser) (identity.User, error) {
	return store.New(conn).CreateUser(ctx, store.CreateUserParams(n))
}

func (Users) UpdateProfile(ctx context.Context, conn database.Conn, p identity.Profile) (identity.User, error) {
	return found(store.New(conn).UpdateUserProfile(ctx, store.UpdateUserProfileParams(p)))
}

func (Users) SetRole(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, role string) error {
	return store.New(conn).SetUserRole(ctx, store.SetUserRoleParams{ID: id, TenantID: tenantID, Role: role})
}

func (Users) SetActive(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, active bool) error {
	return store.New(conn).SetUserActive(ctx, store.SetUserActiveParams{ID: id, TenantID: tenantID, IsActive: active})
}

func (Users) FailedLogin(ctx context.Context, conn database.Conn, id uuid.UUID) (int32, error) {
	u, err := store.New(conn).IncrementFailedLoginAttempts(ctx, id)
	return u.FailedLoginAttempts, err
}

func (Users) Lock(ctx context.Context, conn database.Conn, id uuid.UUID, until time.Time) error {
	return store.New(conn).LockUserAccount(ctx, store.LockUserAccountParams{ID: id, LockedUntil: new(until)})
}

func (Users) LoggedIn(ctx context.Context, conn database.Conn, id uuid.UUID) error {
	return store.New(conn).RecordSuccessfulLogin(ctx, id)
}

func (Users) SetPassword(ctx context.Context, conn database.Conn, id uuid.UUID, hash string, mustChange bool) error {
	return store.New(conn).UpdatePassword(ctx, store.UpdatePasswordParams{ID: id, PasswordHash: &hash, PasswordResetRequired: mustChange})
}

func (Users) SetPIN(ctx context.Context, conn database.Conn, id uuid.UUID, hash string, mustChange bool) error {
	return store.New(conn).UpdatePIN(ctx, store.UpdatePINParams{ID: id, PinHash: &hash, PasswordResetRequired: mustChange})
}

func (Users) ResetPassword(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, hash string) error {
	return store.New(conn).ResetUserPassword(ctx, store.ResetUserPasswordParams{ID: id, TenantID: tenantID, PasswordHash: &hash})
}

func (Users) VerifyEmail(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, email string) (bool, error) {
	n, err := store.New(conn).SetEmailVerified(ctx, store.SetEmailVerifiedParams{ID: id, TenantID: tenantID, Email: &email})
	return n > 0, err
}
