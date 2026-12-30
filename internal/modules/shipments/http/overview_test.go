package http

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// overview is what the module says on the overview.
func (l *list) overview(t *testing.T, tenantID uuid.UUID, board string) (api.Overview, error) {
	t.Helper()
	d := opened()
	d.fails = l.fails
	h := New(Deps{
		Board: l, Positions: l, Page: d, Site: "https://kiflet.example",
		ReadOnly: func(*identity.Principal) bool { return l.readOnly },
		Now:      func() time.Time { return morning }, Zone: addis,
	})
	out := api.Overview{Setup: &api.OverviewSetup{}}
	err := h.FillOverview(t.Context(), &identity.Principal{TenantID: tenantID}, board, &out)
	return out, err
}

func TestFillOverview(t *testing.T) {
	l := &list{loads: []app.Listed{late()}, fails: map[string]error{}}
	got, err := l.overview(t, company, "")
	if err != nil {
		t.Fatal(err)
	}
	f := got.Figures
	if f.Active != 1 || f.OnTheRoad != 1 || f.Attention != 1 || f.Waiting != 2 || f.DeliveredToday != 5 || !got.Setup.Shipment {
		t.Errorf("the figures: %+v, %+v", f, got.Setup)
	}
	first := domain.BoardOf(domain.Boards[0])
	if b := got.Board; b.Tab != domain.Boards[0] || b.ListTab != first.Tab || b.Total != 7 || len(b.Shipments) != 1 ||
		b.Shipments[0].TrackingUrl != "https://kiflet.example/track/ET-20261229-AAAAAAAAAA" || b.Shipments[0].Driver.Name != "Abebe" {
		t.Errorf("the board: %+v", b)
	}
	if l.page != 1 || l.length != 8 || l.asked.Sort != first.Sort || !slices.Equal(l.asked.Statuses, first.Statuses) {
		t.Errorf("asked for page %d of %d, %+v", l.page, l.length, l.asked)
	}
	if len(got.Board.Tabs) != len(domain.Boards) {
		t.Errorf("the tabs: %+v", got.Board.Tabs)
	}
	for _, tab := range got.Board.Tabs {
		if tab.Label == "" || tab.Label == tab.Code || (tab.Count == nil) != (tab.Code == "delivered") {
			t.Errorf("a tab: %+v", tab)
		}
	}
	if a := got.Activity; len(a) != 1 || a[0].Shipment.Id != truck || a[0].Shipment.TrackingNumber != "ET-20261229-AAAAAAAAAA" ||
		!strings.Contains(a[0].Event.Title, "Abebe") || a[0].Event.Lat != nil || a[0].Event.Lng != nil {
		t.Errorf("what last happened: %+v", a)
	}

	for _, code := range domain.Boards {
		if got, err := l.overview(t, company, code); err != nil || got.Board.Tab != code {
			t.Errorf("the group %s: %s, %v", code, got.Board.Tab, err)
		}
	}
}

func TestFillOverviewRefused(t *testing.T) {
	l := &list{fails: map[string]error{"Counts": errors.New("the counts were read")}}
	_, err := l.overview(t, company, "secrets")
	if refused, ok := apperror.As(err); !ok || refused.Field != "board" {
		t.Errorf("a group that there isn't: %v", err)
	}
	for _, what := range []string{"Counts", "DeliveredToday", "List", "LastPositions", "Latest", "DriverNames"} {
		lost := errors.New("the connection was lost")
		l := &list{fails: map[string]error{what: lost}}
		if _, err := l.overview(t, company, ""); !errors.Is(err, lost) {
			t.Errorf("when %s fails: %v", what, err)
		}
	}
	if _, err := (&list{}).overview(t, uuid.New(), ""); err == nil {
		t.Error("another company's loads were given")
	}
}
