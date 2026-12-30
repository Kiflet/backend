package app

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// today is now where the companies are: already 30 December.
func today() time.Time { return now.In(zone) }

func TestCarriedLoads(t *testing.T) {
	company, driver, truck := uuid.New(), uuid.New(), uuid.New()
	sh := store.Shipment{
		ID: uuid.New(), TrackingNumber: "ET-20261229-AAAAAAAAAA", CustomerName: "Hana", Status: "delivered",
		OriginCity: new("Adama"), CreatedAt: now.Add(-time.Hour), ActualDelivery: &now,
	}
	want := fleet.Load{
		ID: sh.ID, TrackingNumber: sh.TrackingNumber, Customer: "Hana", Origin: "Adama", Status: "delivered",
		CreatedAt: now.Add(-time.Hour), DeliveredAt: &now,
	}
	p := databasetest.New()
	p.Finds["ListRecentShipmentsByDriver"] = []any{sh}
	p.Finds["ListRecentShipmentsByVehicle"] = []any{store.ListRecentShipmentsByVehicleRow{Shipment: sh, DriverName: new("Abebe")}}
	c := NewCarried(p, today)

	got, err := c.DriverLoads(t.Context(), company, driver, 10)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("a driver's loads: %+v, %v", got, err)
	}
	of := databasetest.Last[store.ListRecentShipmentsByDriverParams](t, p, "ListRecentShipmentsByDriver")
	if of.TenantID != company || *of.DriverID != driver || of.Limit != 10 {
		t.Errorf("asked for the driver's: %+v", of)
	}

	want.Driver = new("Abebe")
	got, err = c.RecentLoads(t.Context(), company, truck, 5)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("a vehicle's loads: %+v, %v", got, err)
	}
	in := databasetest.Last[store.ListRecentShipmentsByVehicleParams](t, p, "ListRecentShipmentsByVehicle")
	if in.TenantID != company || *in.VehicleID != truck || in.Limit != 5 {
		t.Errorf("asked for the vehicle's: %+v", in)
	}
}

func TestDriverRecord(t *testing.T) {
	company, driver, since := uuid.New(), uuid.New(), now.AddDate(0, 0, -90)
	p := databasetest.New()
	p.Finds["CountCarriedByDriver"] = []any{store.CountCarriedByDriverRow{Today: 1, Month: 2, Total: 3, Active: 4}}
	p.Finds["SummariseDriver"] = []any{store.SummariseDriverRow{Delivered: 5, OnTime: 6, WithEta: 7, AvgHours: 8.5, WithIssues: 9}}
	got, err := NewCarried(p, today).DriverRecord(t.Context(), company, driver, since)
	want := fleet.DriverRecord{
		Active: 4, DeliveredToday: 1, DeliveredThisMonth: 2, DeliveredInAll: 3,
		Lately: fleet.Work{Delivered: 5, WithDueTime: 7, OnTime: 6, Issues: 9, AverageHours: 8.5},
	}
	if err != nil || got != want {
		t.Errorf("the record: %+v, %v; want %+v", got, err, want)
	}
	of := databasetest.Last[store.SummariseDriverParams](t, p, "SummariseDriver")
	if of.TenantID != company || *of.DriverID != driver || !of.Since.Equal(since) {
		t.Errorf("asked how the loads of %+v went", of)
	}
	counted := databasetest.Last[store.CountCarriedByDriverParams](t, p, "CountCarriedByDriver")
	if counted.TenantID != company || *counted.DriverID != driver {
		t.Errorf("counted the loads of %+v", counted)
	}
	// Midnight in Addis Ababa is nine in the evening in UTC, of the day before.
	if day, month := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 21, 0, 0, 0, time.UTC); !counted.DayBegan.Equal(day) ||
		!counted.MonthBegan.Equal(month) {
		t.Errorf("the day began at %v and the month at %v", counted.DayBegan, counted.MonthBegan)
	}
}

func TestCountDriverLoads(t *testing.T) {
	company, driver := uuid.New(), uuid.New()
	p := databasetest.New()
	p.Finds["CountActiveShipmentsByDriver"] = []any{int64(2)}
	if n, err := NewCarried(nil, today).CountDriverLoads(t.Context(), p, company, driver); err != nil || n != 2 {
		t.Errorf("%d loads, %v", n, err)
	}
	of := databasetest.Last[store.CountActiveShipmentsByDriverParams](t, p, "CountActiveShipmentsByDriver")
	if of.TenantID != company || *of.DriverID != driver {
		t.Errorf("counted the loads of %+v", of)
	}
}

func TestCarriedFails(t *testing.T) {
	ctx, id := t.Context(), uuid.New()
	for query, read := range map[string]func(*Carried) error{
		"ListRecentShipmentsByDriver":  func(c *Carried) error { _, err := c.DriverLoads(ctx, id, id, 1); return err },
		"ListRecentShipmentsByVehicle": func(c *Carried) error { _, err := c.RecentLoads(ctx, id, id, 1); return err },
		"CountCarriedByDriver":         func(c *Carried) error { _, err := c.DriverRecord(ctx, id, id, now); return err },
		"SummariseDriver":              func(c *Carried) error { _, err := c.DriverRecord(ctx, id, id, now); return err },
		"CountActiveShipmentsByDriver": func(c *Carried) error { _, err := c.CountDriverLoads(ctx, c.db, id, id); return err },
	} {
		p := databasetest.New()
		p.Finds["CountCarriedByDriver"] = []any{store.CountCarriedByDriverRow{}}
		p.Fails[query] = errLost
		if err := read(NewCarried(p, today)); !errors.Is(err, errLost) {
			t.Errorf("when %s fails: %v", query, err)
		}
	}
}
