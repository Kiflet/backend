// Package app is the customer module's use cases. Tracking follows a load by its
// number, Lookups list a phone's loads to whoever proves that they hold it, and
// Confirmations are what the link texted with a delivery opens. None of these people
// has an account: each use case finds the load, and goes on as its company.
package app

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// companies are the companies' settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// trackedLoads are the loads by their numbers (shipments/app.Service).
type trackedLoads interface {
	ByTrackingNumber(ctx context.Context, conn database.Conn, number string) (shipments.Shipment, error)
	PublicEvents(ctx context.Context, conn database.Conn, load uuid.UUID) ([]shipments.PublicEvent, error)
}

// trail is where the trucks have been, which internal/service still has.
type trail interface {
	// LastFix is where a load on the road was last seen, nil for never.
	LastFix(ctx context.Context, load shipments.Shipment) (*shipments.Seen, error)
}

// Tracking follows a load by its number.
type Tracking struct {
	db        database.Conn
	loads     trackedLoads
	companies companies
	trail     trail
	now       func() time.Time
	log       *slog.Logger
}

// TrackingDeps are what Tracking needs of the rest of the app.
type TrackingDeps struct {
	DB        database.Conn
	Loads     trackedLoads
	Companies companies
	Trail     trail
	Now       func() time.Time
	Log       *slog.Logger
}

// NewTracking makes Tracking.
func NewTracking(d TrackingDeps) *Tracking {
	return &Tracking{db: d.DB, loads: d.Loads, companies: d.Companies, trail: d.Trail, now: d.Now, log: d.Log}
}

// Track is what anyone with a tracking number may see. Its words are in lang or, when
// that is empty, in the language that the company writes to its customers in.
func (t *Tracking) Track(ctx context.Context, number, lang string) (*domain.Tracking, error) {
	load, err := t.loads.ByTrackingNumber(ctx, t.db, strings.ToUpper(strings.TrimSpace(number)))
	if apperror.IsNotFound(err) {
		return nil, domain.ErrNumberUnknown
	}
	if err != nil {
		return nil, err
	}
	ctx = database.ForCompany(ctx, load.TenantID)
	company, err := t.companies.Get(ctx, t.db, load.TenantID)
	if err != nil {
		return nil, err
	}
	history, err := t.loads.PublicEvents(ctx, t.db, load.ID)
	if err != nil {
		return nil, err
	}
	tracking := domain.Track(load, company, lang, t.now())
	tracking.Tell(history)
	if shipments.IsOnRoad(load.Status) {
		seen, err := t.trail.LastFix(ctx, load)
		if err != nil { // the page is worth showing without it
			t.log.ErrorContext(ctx, "tracking page shown without the truck's position", logger.Err(err))
		}
		if seen != nil {
			tracking.SeenAt(seen.Lat, seen.Lng, seen.At)
		}
	}
	return tracking, nil
}
