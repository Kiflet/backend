package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
)

// Texts is what this package needs of the texts the notify module sends
// (notify/app.Texts).
type Texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
	PartsSentSince(ctx context.Context, conn database.Conn, tenantID uuid.UUID, since time.Time) (int64, error)
	CodesSince(ctx context.Context, conn database.Conn, since time.Time) (int64, error)
	RequeueStuck(ctx context.Context) error
	DeleteOld(ctx context.Context, before, reportsBefore time.Time) error
}

// Emails is what it needs of the module's email (notify/app.Emails).
type Emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
	RequeueStuck(ctx context.Context) error
	DeleteOld(ctx context.Context, before time.Time) error
}

// Pushes is what it needs of the module's pushes to drivers' phones
// (notify/app.Pushes).
type Pushes interface {
	CheckReceipts(ctx context.Context) error
	Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
}
