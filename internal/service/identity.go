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
	Start(ctx context.Context, conn database.Conn, n identity.NewSession) (*identity.SignedIn, error)
	EndAll(ctx context.Context, conn database.Conn, userID uuid.UUID) error
	DeleteExpired(ctx context.Context) error
}

// Codes is what it needs of the codes sent by SMS (identity/app.Codes).
type Codes interface {
	Send(ctx context.Context, n identity.NewCode) error
	Verify(ctx context.Context, phone string, purpose identity.CodePurpose, code string) (uuid.UUID, error)
	Consume(ctx context.Context, conn database.Conn, id uuid.UUID) error
	Check(ctx context.Context, phone string, purpose identity.CodePurpose, code string) error
	DeleteExpired(ctx context.Context) error
}

// Access is what it needs of the links sent by email (identity/app.Access).
type Access interface {
	AskToConfirm(ctx context.Context, tx *database.Tx, u identity.User, why string) error
	DeleteOldLinks(ctx context.Context, before time.Time) error
}

// randomToken is n random bytes, as text that an address may hold.
func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // it never fails
	return base64.RawURLEncoding.EncodeToString(b)
}
