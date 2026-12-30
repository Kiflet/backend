package service

import (
	"context"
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
