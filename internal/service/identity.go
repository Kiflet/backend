package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
)

// ClientInfo is where a request came from.
type ClientInfo = identity.ClientInfo

// Sessions is what this package needs of who is signed in
// (identity/app.Sessions).
type Sessions interface {
	EndAll(ctx context.Context, conn database.Conn, userID uuid.UUID) error
	DeleteExpired(ctx context.Context) error
}

// Codes is what it needs of the codes sent by SMS (identity/app.Codes).
type Codes interface {
	Send(ctx context.Context, n identity.NewCode) error
	Check(ctx context.Context, phone string, purpose identity.CodePurpose, code string) error
	DeleteExpired(ctx context.Context) error
}

// Access is what it needs of the links sent by email and the sign-ups that
// wait (identity/app.Access).
type Access interface {
	DeleteOldLinks(ctx context.Context, before time.Time) error
	DeleteOldSignUps(ctx context.Context, before time.Time) error
}

// People is what it reads of a company's people (identity/app.Users).
type People interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
	Staff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]identity.User, error)
	CountStaff(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
	CountDrivers(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
}

// Accounts opens and changes what a driver signs in with
// (identity/app.Accounts).
type Accounts interface {
	Open(ctx context.Context, tx *database.Tx, n identity.NewAccount) (identity.Added, error)
	Hold(ctx context.Context, tx *database.Tx, company, id uuid.UUID) (identity.Account, error)
	Save(ctx context.Context, tx *database.Tx, was identity.Account, now identity.Contact) (identity.Account, error)
	SetActive(ctx context.Context, tx *database.Tx, company, id uuid.UUID, active bool) error
}

// ForIdentity is what the identity module needs of billing, which is still in
// this package.
type ForIdentity struct{ billing *BillingService }

// RequireWritable refuses a company whose account is read-only.
func (f ForIdentity) RequireWritable(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error {
	return f.billing.requireWritableCompany(ctx, conn, tenantID)
}

// ChoosePlan has a company that has just signed up pay for the plan it chose.
// It is the invoice's ID.
func (f ForIdentity) ChoosePlan(
	ctx context.Context, admin *Principal, plan, cycle string, from ClientInfo,
) (uuid.UUID, error) {
	change, err := f.billing.ChoosePlan(ctx, admin, plan, cycle, from)
	if err != nil {
		return uuid.Nil, err
	}
	return change.Invoice.ID, nil
}

// randomToken is n random bytes, as text that an address may hold.
func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // it never fails
	return base64.RawURLEncoding.EncodeToString(b)
}
