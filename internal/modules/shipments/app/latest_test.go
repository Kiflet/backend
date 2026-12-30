package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/events"
)

// boardOf is the list of the loads that a database holds.
func boardOf(p *databasetest.Postgres) *Board {
	return NewBoard(BoardDeps{DB: p, Loads: New(events.Bus(nil)), Today: func() time.Time { return now.In(zone) }})
}

func TestLatest(t *testing.T) {
	p, company := databasetest.New(), uuid.New()
	p.Finds["ListLatestEvents"] = []any{
		store.ListLatestEventsRow{ShipmentEvent: store.ShipmentEvent{EventType: "created"}, TrackingNumber: "ET-20261229-AAAAAAAAAA"},
	}
	got, err := boardOf(p).Latest(t.Context(), company, 20)
	if err != nil || len(got) != 1 || got[0].EventType != "created" || got[0].TrackingNumber != "ET-20261229-AAAAAAAAAA" {
		t.Errorf("the latest: %+v, %v", got, err)
	}
	asked := databasetest.Last[store.ListLatestEventsParams](t, p, "ListLatestEvents")
	if asked != (store.ListLatestEventsParams{TenantID: company, Limit: 20}) {
		t.Errorf("asked for %+v", asked)
	}
	p.Fails["ListLatestEvents"] = errLost
	if _, err := boardOf(p).Latest(t.Context(), company, 20); !errors.Is(err, errLost) {
		t.Errorf("when it can't be read: %v", err)
	}
}

// TestDeliveredToday: the day is the companies', who are three hours ahead.
func TestDeliveredToday(t *testing.T) {
	p, company := databasetest.New(), uuid.New()
	p.Finds["CountDeliveredSince"] = []any{int64(4)}
	got, err := boardOf(p).DeliveredToday(t.Context(), company)
	if err != nil || got != 4 {
		t.Errorf("delivered today: %d, %v", got, err)
	}
	asked := databasetest.Last[store.CountDeliveredSinceParams](t, p, "CountDeliveredSince")
	if began := time.Date(2026, 12, 30, 0, 0, 0, 0, zone); asked.TenantID != company || !asked.ActualDelivery.Equal(began) {
		t.Errorf("asked for %+v, want those since %s", asked, began)
	}
	p.Fails["CountDeliveredSince"] = errLost
	if _, err := boardOf(p).DeliveredToday(t.Context(), company); !errors.Is(err, errLost) {
		t.Errorf("when they can't be counted: %v", err)
	}
}
