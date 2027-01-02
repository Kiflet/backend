package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/api"
)

// desk is a load's page, played: one load on the road from Addis Ababa to Adama.
type desk struct {
	*office
	whole    app.Whole
	company  tenancy.Company
	names    map[uuid.UUID]string
	readOnly bool
	fails    map[string]error
}

func opened() *desk {
	d := &desk{office: booked(), names: map[uuid.UUID]string{driver: "Abebe"}, fails: map[string]error{}}
	d.load.Status, d.load.DriverID, d.load.VehicleID = domain.StatusInTransit, &driver, &truck
	d.load.OriginCity, d.load.OriginLat, d.load.OriginLng = new("Addis Ababa"), new(8.99), new(38.75)
	d.load.DestinationLat, d.load.DestinationLng, d.load.DestinationPrecise = new(8.54), new(39.27), true
	d.load.EstimatedDelivery, d.load.EtaManual, d.load.CreatedAt = new(morning.Add(-time.Hour)), true, morning.Add(-9*time.Hour)
	vehicle := fleet.Vehicle{ID: truck}
	vehicle.Plate, vehicle.Type = "3-A1 AA", "tanker"
	d.whole = app.Whole{
		Carrier: app.Carrier{
			Driver:  &app.Driver{ID: driver, Name: "Abebe", Phone: new("+251911223344"), SyncedAt: new(morning.Add(-time.Minute).In(addis))},
			Vehicle: &vehicle,
		},
		History:   []shipments.Event{{EventType: "created", ActorName: "Almaz", Source: "web", OccurredAt: morning.Add(-9 * time.Hour)}},
		Seen:      &shipments.Seen{Lat: 8.59, Lng: 39.12, SpeedKPH: new(52.5), Battery: new(80), At: morning.Add(-time.Minute).In(addis)},
		Documents: 2, Charged: new(int64(900_000)),
	}
	d.company = tenancy.Company{Settings: tenancy.Settings{Name: "Selam", ContactPhone: "+251911000000"}}
	return d
}

func (d *desk) Whole(_ context.Context, sh shipments.Shipment) (app.Whole, error) {
	whole := d.whole
	whole.Shipment = sh
	return whole, d.fails["Whole"]
}

func (d *desk) Waybill(context.Context, shipments.Shipment) (app.Waybill, error) {
	return app.Waybill{Carrier: d.whole.Carrier, Company: d.company}, d.fails["Waybill"]
}

func (d *desk) History(context.Context, shipments.Shipment) ([]shipments.Event, error) {
	return d.whole.History, d.fails["History"]
}

func (d *desk) LastSeen(context.Context, shipments.Shipment) (*shipments.Seen, error) {
	return d.whole.Seen, d.fails["LastSeen"]
}

func (d *desk) DriverNames(_ context.Context, tenantID uuid.UUID) (map[uuid.UUID]string, error) {
	if tenantID != company {
		return nil, errors.New("another company's")
	}
	return d.names, d.fails["DriverNames"]
}

// get asks for a part of the load's page; "" is the load itself.
func (d *desk) get(t *testing.T, part string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, New(Deps{
		Bookings: d, Page: d, Site: "https://kiflet.example", Now: func() time.Time { return morning },
		ReadOnly: func(p *identity.Principal) bool { return p.TenantID == company && d.readOnly },
	}), http.MethodGet, "/shipments/"+d.load.TrackingNumber+part, "", nil)
}

func (d *desk) overview(t *testing.T) api.ShipmentOverview {
	t.Helper()
	var out api.ShipmentOverview
	read(t, d.get(t, "/overview"), http.StatusOK, &out)
	return out
}

func TestGetShipment(t *testing.T) {
	d := opened()
	w := d.get(t, "")
	var got api.Shipment
	read(t, w, http.StatusOK, &got)
	if got.Id != d.load.ID || got.TrackingUrl != "https://kiflet.example/track/"+d.load.TrackingNumber || w.Header().Get("ETag") != `"4"` {
		t.Errorf("answered %+v, version %s", got, w.Header().Get("ETag"))
	}
}

func TestGetShipmentOverview(t *testing.T) {
	d := opened()
	w := d.get(t, "/overview")
	var got api.ShipmentOverview
	read(t, w, http.StatusOK, &got)
	if got.Shipment.Id != d.load.ID || w.Header().Get("ETag") != `"4"` || !strings.Contains(w.Body.String(), `"cargo":`) {
		t.Errorf("of the load %+v, version %s", got.Shipment, w.Header().Get("ETag"))
	}
	if !got.OriginPinned || !got.DestinationPinned || !got.DueByOffice || !got.Late || got.OnTime != nil {
		t.Errorf("where and when: %+v", got)
	}
	if got.BookedBy != "Almaz" || got.EventCount != 1 || got.DocumentCount != 2 || *got.ChargesSantim != 900_000 {
		t.Errorf("summed up as %+v", got)
	}
	want := &api.TripDriver{
		Id: driver, Name: "Abebe", Phone: new("+251911223344"), LastSyncAt: new(morning.Add(-time.Minute)),
		Connection: got.Driver.Connection,
	}
	if !reflect.DeepEqual(got.Driver, want) || got.Driver.Connection.Code != "live" {
		t.Errorf("driven by %+v", got.Driver)
	}
	if v := got.Vehicle; v.Id != truck || v.Plate != "3-A1 AA" || *v.Type != (api.CodeLabel{Code: "tanker", Label: "Tanker"}) {
		t.Errorf("in %+v", v)
	}
	if !slices.Equal(got.QuickMessages, domain.QuickMessages) || got.Proof != nil || got.Confirmation != nil || got.DetailsRemovedAt != nil {
		t.Errorf("besides: %+v", got)
	}
	var moves []string
	for _, m := range got.Moves {
		moves = append(moves, m.Status)
		if m.Label == "" || m.WithoutProof != (m.Status == domain.StatusDelivered) {
			t.Errorf("offers %+v", m)
		}
	}
	if !slices.Equal(moves, []string{"delayed", "arrived", "issue", "delivered"}) || len(got.CancelReasons) == 0 {
		t.Errorf("offers %v, and to cancel for %v", moves, got.CancelReasons)
	}
}

// The office reads at once what the driver says is wrong, and since when.
func TestOverviewOfAProblem(t *testing.T) {
	d := opened()
	if got := d.overview(t); got.StatusNote != nil || got.StatusSince != nil {
		t.Errorf("nothing was said, and yet %v since %v", got.StatusNote, got.StatusSince)
	}
	d.load.Status, d.load.StatusReason = domain.StatusIssue, new("vehicle_breakdown")
	d.load.StatusNote, d.load.StatusChangedAt = new("Flat tyre at Mojo"), new(morning.Add(-10*time.Minute).In(addis))
	got := d.overview(t)
	if *got.StatusNote != "Flat tyre at Mojo" || *got.StatusSince != morning.Add(-10*time.Minute) || got.Shipment.StatusReason.Code != "vehicle_breakdown" {
		t.Errorf("a problem: %q since %v, because of %+v", *got.StatusNote, got.StatusSince, got.Shipment.StatusReason)
	}
}

func TestOverviewWithLittle(t *testing.T) {
	d := opened()
	d.load.Status, d.load.DriverID, d.load.OriginLat = domain.StatusPending, nil, nil
	d.whole = app.Whole{Carrier: app.Carrier{Vehicle: &fleet.Vehicle{ID: truck}}}
	got := d.overview(t)
	if got.Driver != nil || got.Vehicle.Type != nil || got.BookedBy != "" || got.ChargesSantim != nil {
		t.Errorf("answered %+v", got)
	}
	if trip := got.Trip; trip.LastSeen != nil || trip.Progress != nil || trip.TotalKm != nil || trip.LeftKm != nil {
		t.Errorf("the trip: %+v", trip)
	}
	if body := d.get(t, "/overview").Body.String(); !strings.Contains(body, `"to_review":[]`) || !strings.Contains(body, `"moves":[]`) {
		t.Errorf("its lists aren't empty ones: %s", body)
	}
}

func TestOverviewAfterDelivery(t *testing.T) {
	d := opened()
	d.load.Status, d.load.ActualDelivery = domain.StatusDelivered, new(morning)
	d.load.CustomerConfirmedAt, d.load.CustomerFeedback = new(morning.In(addis)), new("Two bags torn")
	got := d.overview(t)
	if *got.OnTime || got.Late || got.Trip.LastSeen != nil || *got.Trip.LeftKm != 0 || *got.Trip.Progress != 100 {
		t.Errorf("delivered an hour late: %+v", got)
	}
	if c := got.Confirmation; c.At != morning || *c.Problem != "Two bags torn" {
		t.Errorf("confirmed %+v", c)
	}
	if len(got.CancelReasons) != 0 || len(got.Moves) != 0 {
		t.Errorf("still offers %v and %v", got.Moves, got.CancelReasons)
	}
	d.load.EstimatedDelivery = new(morning)
	if got := d.overview(t); !*got.OnTime {
		t.Error("delivered when it was due, and called late")
	}
}

func TestOverviewTrip(t *testing.T) {
	d := opened()
	trip := d.overview(t).Trip
	if len(trip.Stages) != 5 || trip.Stages[0].Label == "" || *trip.Stages[0].At != morning.Add(-9*time.Hour) || !trip.Stages[2].Current {
		t.Errorf("the stages: %+v", trip.Stages)
	}
	if *trip.LeftKm > 20 || *trip.TotalKm < 70 || *trip.Progress < 70 || *trip.Progress > 90 || trip.ToleranceM <= 0 {
		t.Errorf("%v of %v km left, %v%%, within %v m", *trip.LeftKm, *trip.TotalKm, *trip.Progress, trip.ToleranceM)
	}
	at := trip.LastSeen
	if at.Lat != 8.59 || at.Lng != 39.12 || at.At != morning.Add(-time.Minute) || at.Near != "Mojo" || at.NearKm > 2 ||
		*at.SpeedKph != 52.5 || *at.Battery != 80 {
		t.Errorf("last seen %+v", at)
	}
	d.whole.Seen.At = morning.Add(-time.Hour)
	if at := d.overview(t).Trip.LastSeen; at == nil || at.SpeedKph != nil {
		t.Errorf("an hour ago: %+v", at)
	}
	for status, shown := range map[string]bool{
		domain.StatusPending: false, domain.StatusAssigned: true, domain.StatusArrived: true,
		domain.StatusDelivered: false, domain.StatusCancelled: false,
	} {
		d.load.Status = status
		if at := d.overview(t).Trip.LastSeen; (at != nil) != shown {
			t.Errorf("%s: last seen %+v", status, at)
		}
	}
}

func TestOverviewActions(t *testing.T) {
	for name, c := range map[string]struct {
		change func(d *desk)
		want   string
	}{
		"on the road":          {func(*desk) {}, "update assign cancel message note add_document add_charge"},
		"hasn't paid":          {func(d *desk) { d.readOnly = true }, "update assign cancel message note"},
		"without one":          {func(d *desk) { d.load.DriverID = nil }, "update assign cancel note add_document add_charge"},
		"delivered":            {func(d *desk) { d.load.Status = domain.StatusDelivered }, "add_document add_charge"},
		"its people forgotten": {func(d *desk) { d.load.Status, d.load.AnonymisedAt = domain.StatusDelivered, &morning }, "add_charge"},
	} {
		d := opened()
		c.change(d)
		if got := d.overview(t).Actions; strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, want %s", name, got, c.want)
		}
	}
}

func TestOverviewProofs(t *testing.T) {
	d := opened()
	held := proof.Delivery{
		ID: uuid.New(), State: proof.Held, Driver: new("Abebe"), ReceivedBy: "Hana", ReceivedByPhone: new("0911"), Notes: "At the gate",
		RecordedAt: morning.In(addis), Signed: true, Photos: []int{1, 2}, At: &proof.Place{Lat: 8.5, Lng: 39.2},
		Verified: new(false), DistanceM: new(4200.5), AwayBecause: new("site_moved"), HeldBecause: "reassigned",
	}
	dismissed := proof.Delivery{ID: uuid.New(), State: proof.Dismissed, HeldBecause: "eaten", ReviewedAt: new(morning.In(addis)), ReviewedBy: new("Almaz")}
	d.whole.ToReview = []proof.Delivery{held, dismissed}

	got := d.overview(t).ToReview
	media := "/api/v1/shipments/" + d.load.ID.String() + "/pods/" + held.ID.String() + "/media/"
	want := api.DeliveryProof{
		Id: held.ID, State: "held", Driver: new("Abebe"), ReceivedBy: "Hana", ReceivedByPhone: new("0911"), Notes: "At the gate",
		RecordedAt: morning, Lat: new(8.5), Lng: new(39.2), LocationVerified: new(false), DistanceM: new(4200.5),
		LocationReason: got[0].LocationReason, HeldReason: got[0].HeldReason, Actions: []string{"accept", "dismiss"},
		Media: []api.DeliveryPicture{{Kind: "signature", Url: media + "0"}, {Kind: "photo", Url: media + "1"}, {Kind: "photo", Url: media + "2"}},
	}
	if !reflect.DeepEqual(got[0], want) || got[0].LocationReason.Code != "site_moved" || got[0].HeldReason.Code != "reassigned" || got[0].HeldReason.Label == "" {
		t.Errorf("held: %+v", got[0])
	}
	if p := got[1]; len(p.Actions) != 0 || len(p.Media) != 0 || p.Lat != nil || *p.ReviewedAt != morning || *p.ReviewedBy != "Almaz" ||
		p.HeldReason.Code != "eaten" || p.HeldReason.Label != proof.WhyHeld("office", "changed") {
		t.Errorf("dismissed: %+v", p)
	}

	// Once a proof is accepted, the others can only be dismissed.
	accepted := held
	accepted.ID, accepted.State, accepted.SyncedAt, accepted.Verified = uuid.New(), proof.Accepted, new(morning.In(addis)), new(true)
	d.whole.Proof = &accepted
	all := d.overview(t)
	if p := all.Proof; p.Id != accepted.ID || p.State != "accepted" || *p.SyncedAt != morning || p.HeldReason != nil || p.LocationReason != nil || len(p.Actions) != 0 {
		t.Errorf("accepted: %+v", p)
	}
	if !slices.Equal(all.ToReview[0].Actions, []string{"dismiss"}) {
		t.Errorf("with one accepted, offers %v", all.ToReview[0].Actions)
	}
	d.whole.Proof, d.load.AnonymisedAt = nil, &morning
	if got := d.overview(t).ToReview[0].Actions; !slices.Equal(got, []string{"dismiss"}) {
		t.Errorf("with its people forgotten, offers %v", got)
	}
}

func TestGetWaybill(t *testing.T) {
	d := opened()
	var got api.Waybill
	w := d.get(t, "/waybill")
	read(t, w, http.StatusOK, &got)
	if got.Shipment.Id != d.load.ID || got.Company != (api.WaybillCompany{Name: "Selam", Phone: got.Company.Phone}) || *got.Company.Phone != "+251911000000" {
		t.Errorf("the waybill: %+v", got)
	}
	if got.Driver.Name != "Abebe" || *got.Driver.Phone != "+251911223344" || *got.Plate != "3-A1 AA" || w.Header().Get("ETag") != "" {
		t.Errorf("carried by %+v in %v", got.Driver, got.Plate)
	}
	d.whole.Carrier = app.Carrier{}
	read(t, d.get(t, "/waybill"), http.StatusOK, &got)
	if got.Driver != nil || got.Plate != nil {
		t.Errorf("carried by no one yet: %+v in %v", got.Driver, got.Plate)
	}
}

func TestPageIsRefused(t *testing.T) {
	for part, uses := range map[string][]string{
		"": nil, "/overview": {"Whole"}, "/waybill": {"Waybill"}, "/events": {"History", "LastSeen"}, "/timeline": {"History", "DriverNames"},
	} {
		d := opened()
		missing := call(t, New(Deps{Bookings: d, Page: d}), http.MethodGet, "/shipments/ET-20261229-BBBBBBBBBB"+part, "", nil)
		if missing.Code != http.StatusNotFound {
			t.Errorf("%q of no load: %d %s", part, missing.Code, missing.Body)
		}
		for _, use := range uses {
			d := opened()
			d.fails[use] = errors.New("the database is down")
			if w := d.get(t, part); w.Code != http.StatusInternalServerError {
				t.Errorf("%q without %s: %d %s", part, use, w.Code, w.Body)
			}
		}
	}
}
