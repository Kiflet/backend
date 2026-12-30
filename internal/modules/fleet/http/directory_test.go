package http

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// listing plays the list of drivers for a company's own systems.
type listing struct {
	drivers []domain.ListedDriver
	fails   error
	company uuid.UUID
	asked   app.DriverFilter
}

func (l *listing) Find(_ context.Context, tenantID uuid.UUID, f app.DriverFilter) ([]domain.ListedDriver, error) {
	l.company, l.asked = tenantID, f
	return l.drivers, l.fails
}

func TestListDrivers(t *testing.T) {
	abebe := onTheRoad().page.Now
	gone := domain.ListedDriver{ID: uuid.New(), Name: "Removed driver"}
	l := &listing{drivers: []domain.ListedDriver{abebe, gone}}
	seen := abebe.App.LastSyncAt.UTC()
	want := []api.Driver{
		{
			Id: abebe.ID, Name: "Abebe", Phone: "0911234567", Active: true, VehiclePlate: "3-A1 AA", ActiveShipments: 2,
			LastSyncAt: &seen,
		},
		{Id: gone.ID, Name: "Removed driver"},
	}
	for query, filter := range map[string]app.DriverFilter{
		"":                    {ActiveOnly: true},
		"?active=true&q=abe":  {ActiveOnly: true, Search: "abe"},
		"?active=false&q=abe": {Search: "abe"},
	} {
		var got struct{ Data []api.Driver }
		res := request(t, Deps{Directory: l}, "admin", "GET", "/drivers"+query, "", nil, &got)
		if res.StatusCode != http.StatusOK || !reflect.DeepEqual(got.Data, want) {
			t.Errorf("%q is answered %d: %+v", query, res.StatusCode, got.Data)
		}
		if l.asked != filter || l.company != company {
			t.Errorf("%q asks for %+v of %s", query, l.asked, l.company)
		}
	}
	l.fails = errors.New("the connection was lost")
	if res := request(t, Deps{Directory: l}, "admin", "GET", "/drivers", "", nil, nil); res.StatusCode != http.StatusInternalServerError {
		t.Errorf("when they can't be read: %d", res.StatusCode)
	}
}
