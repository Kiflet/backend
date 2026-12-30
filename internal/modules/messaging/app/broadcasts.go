// Package app is the messaging module's use cases, on Postgres.
package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/messaging/domain"
	"github.com/kiflet/backend/internal/modules/messaging/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

const (
	// latest is how many of the messages sent the office is shown.
	latest = 20
	// retention is how long a message is kept.
	retention = 180 * 24 * time.Hour
)

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error
}

// companies are the companies and their settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// texts send SMS (notify/app.Texts).
type texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
}

// bus tells the rest of the app what happened (events.Bus).
type bus interface {
	Publish(ctx context.Context, tx *database.Tx, e events.Event) error
}

// auditLog records who did what (audit.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// Broadcasts are the messages to every driver on the road.
type Broadcasts struct {
	db        db
	companies companies
	texts     texts
	bus       bus
	audit     auditLog
	now       func() time.Time
}

// Deps are what Broadcasts needs of the rest of the app.
type Deps struct {
	DB        db
	Companies companies
	Texts     texts
	Bus       bus
	Audit     auditLog
	Now       func() time.Time
}

// NewBroadcasts makes Broadcasts.
func NewBroadcasts(d Deps) *Broadcasts {
	return &Broadcasts{db: d.DB, companies: d.Companies, texts: d.Texts, bus: d.Bus, audit: d.Audit, now: d.Now}
}

// OnTheRoad are the drivers whom a message would reach now, by name.
func (b *Broadcasts) OnTheRoad(ctx context.Context, tenantID uuid.UUID) ([]domain.Recipient, error) {
	return onTheRoad(ctx, b.db, tenantID)
}

func onTheRoad(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]domain.Recipient, error) {
	rows, err := store.New(conn).ListDriversOnTheRoad(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("the drivers on the road: %w", err)
	}
	out := make([]domain.Recipient, len(rows))
	for i, r := range rows {
		out[i] = domain.Recipient{
			ID: r.ID, Name: r.FullName, Phone: r.Phone, LastSyncAt: r.LastSyncAt, Loads: int(r.Shipments),
		}
	}
	return out, nil
}

// Latest are the messages that a company sent last, newest first.
func (b *Broadcasts) Latest(ctx context.Context, tenantID uuid.UUID) ([]domain.Sent, error) {
	rows, err := store.New(b.db).ListBroadcasts(ctx, store.ListBroadcastsParams{TenantID: tenantID, Limit: latest})
	if err != nil {
		return nil, fmt.Errorf("the messages to every driver: %w", err)
	}
	out := make([]domain.Sent, len(rows))
	for i, r := range rows {
		out[i] = domain.Sent{
			ID: r.ID, Body: r.Body, Sender: r.SenderName, At: r.CreatedAt,
			Drivers: int(r.Recipients), Texted: int(r.BySms),
		}
	}
	return out, nil
}

// ForDriver are the messages that reached a driver, newest first.
func (*Broadcasts) ForDriver(
	ctx context.Context, conn database.Conn, q messaging.DriverQuery,
) ([]messaging.Message, error) {
	rows, err := store.New(conn).ListDriverBroadcasts(ctx, store.ListDriverBroadcastsParams{
		TenantID: q.TenantID, DriverID: q.DriverID, Ids: q.IDs, Since: q.Since, MaxMessages: q.Max,
	})
	if err != nil {
		return nil, fmt.Errorf("the messages to every driver that one got: %w", err)
	}
	out := make([]messaging.Message, len(rows))
	for i, r := range rows {
		out[i] = messaging.Message{ID: r.ID, Body: r.Body, Sender: r.SenderName, At: r.CreatedAt}
	}
	return out, nil
}

// DeleteOld deletes every company's messages past keeping.
func (b *Broadcasts) DeleteOld(ctx context.Context) error {
	if err := store.New(b.db).DeleteOldBroadcasts(ctx, b.now().Add(-retention)); err != nil {
		return fmt.Errorf("old messages to every driver: %w", err)
	}
	return nil
}
