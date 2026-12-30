package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// gathered is a load on the road, with all that the other modules know of it.
type gathered struct {
	*cabinet
	load    shipments.Shipment
	driver  uuid.UUID
	truck   uuid.UUID
	synced  time.Time
	proofs  []proof.Delivery
	seen    *shipments.Seen
	company tenancy.Company
}

func onTheRoad() *gathered {
	g := &gathered{
		cabinet: filled(), driver: uuid.New(), truck: uuid.New(), synced: now.Add(-time.Minute),
		seen: &shipments.Seen{Lat: 8.6, Lng: 39.1, At: now},
	}
	g.load = shipments.Shipment{
		ID: uuid.New(), TenantID: uuid.New(), Status: domain.StatusDelayed,
		DriverID: &g.driver, VehicleID: &g.truck, CreatedAt: now.Add(-5 * time.Hour),
	}
	g.company = tenancy.Company{ID: g.load.TenantID, Settings: tenancy.Settings{Name: "Selam"}}
	moved := func(to string, ago time.Duration) store.ShipmentEvent {
		return store.ShipmentEvent{EventType: "status_changed", ToStatus: &to, CreatedAt: now.Add(-ago)}
	}
	g.finds["ListShipmentEvents"] = []any{
		store.ShipmentEvent{EventType: "created", ActorName: "Almaz", CreatedAt: now.Add(-5 * time.Hour)},
		moved(domain.StatusAssigned, 4*time.Hour), moved(domain.StatusInTransit, 3*time.Hour),
		moved(domain.StatusDelayed, 2*time.Hour), moved(domain.StatusInTransit, time.Hour),
	}
	return g
}

func (g *gathered) page() *Page {
	return NewPage(PageDeps{
		DB: g.cabinet, Companies: companyOf{g}, People: g, Phones: g, Fleet: g,
		Papers: g.papers(), Deliveries: g, Trail: g,
	})
}

func (g *gathered) Get(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	if tenantID != g.load.TenantID || id != g.driver {
		return identity.User{}, identity.ErrNoUser
	}
	return identity.User{ID: id, FullName: "Abebe", Phone: new("+251911223344")}, g.fails["person"]
}

func (g *gathered) LastSync(context.Context, database.Conn, uuid.UUID) (time.Time, error) {
	return g.synced, g.fails["LastSync"]
}

func (g *gathered) Vehicle(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error) {
	if tenantID != g.load.TenantID || id != g.truck {
		return fleet.Vehicle{}, fleet.ErrNoVehicle
	}
	return fleet.Vehicle{ID: id}, g.fails["Vehicle"]
}

func (g *gathered) DriverNames(context.Context, database.Conn, uuid.UUID) ([]fleet.DriverName, error) {
	return []fleet.DriverName{{ID: g.driver, Name: "Abebe"}, {ID: uuid.New(), Name: "Bekele"}}, g.fails["DriverNames"]
}

func (g *gathered) Deliveries(context.Context, uuid.UUID, uuid.UUID) ([]proof.Delivery, error) {
	return g.proofs, g.fails["Deliveries"]
}

func (g *gathered) LastSeen(context.Context, shipments.Shipment) (*shipments.Seen, error) {
	return g.seen, g.fails["LastSeen"]
}

// companyOf is the tenancy module, whose Get isn't the one of the people.
type companyOf struct{ *gathered }

func (c companyOf) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	if id != c.company.ID {
		return tenancy.Company{}, errors.New("no such company")
	}
	return c.company, c.fails["company"]
}

func TestWhole(t *testing.T) {
	g := onTheRoad()
	whole, err := g.page().Whole(t.Context(), g.load)
	if err != nil {
		t.Fatal(err)
	}
	if d := whole.Driver; d == nil || d.ID != g.driver || d.Name != "Abebe" || *d.Phone != "+251911223344" || !d.SyncedAt.Equal(g.synced) {
		t.Errorf("driven by %+v", d)
	}
	if whole.ID != g.load.ID || whole.Vehicle == nil || whole.Vehicle.ID != g.truck || whole.Seen != g.seen {
		t.Errorf("gathered %+v", whole)
	}
	if len(whole.History) != 5 || whole.History[0].ActorName != "Almaz" || whole.Documents != 1 || *whole.Charged != 850_000 {
		t.Errorf("%d events, %d documents, charged %v", len(whole.History), whole.Documents, whole.Charged)
	}
	if whole.Proof != nil || len(whole.ToReview) != 0 {
		t.Errorf("proofs of a load on the road: %+v, %+v", whole.Proof, whole.ToReview)
	}
	if asked := g.gave["ListShipmentEvents"][0]; !slices.Contains(asked, any(g.load.TenantID)) || !slices.Contains(asked, any(g.load.ID)) {
		t.Errorf("its history is asked for by %v", asked)
	}
}

func TestWholeOfALoadWithLittle(t *testing.T) {
	g := onTheRoad()
	g.synced, g.seen, g.finds["ListShipmentCharges"] = time.Time{}, nil, nil
	whole, err := g.page().Whole(t.Context(), g.load)
	if err != nil || whole.Driver.SyncedAt != nil || whole.Seen != nil || whole.Charged != nil {
		t.Errorf("never heard from: %+v, %v", whole, err)
	}
	// Who and what carried it may have been removed since.
	g.load.DriverID, g.load.VehicleID = new(uuid.New()), new(uuid.New())
	if whole, err := g.page().Whole(t.Context(), g.load); err != nil || whole.Driver != nil || whole.Vehicle != nil {
		t.Errorf("gone: %+v, %v", whole.Carrier, err)
	}
	g.load.DriverID, g.load.VehicleID = nil, nil
	if whole, err := g.page().Whole(t.Context(), g.load); err != nil || whole.Driver != nil || whole.Vehicle != nil {
		t.Errorf("not given: %+v, %v", whole.Carrier, err)
	}
}

func TestWholeSortsTheProofs(t *testing.T) {
	accepted := proof.Delivery{ID: uuid.New(), State: proof.Accepted}
	held, dismissed := proof.Delivery{ID: uuid.New(), State: proof.Held}, proof.Delivery{ID: uuid.New(), State: proof.Dismissed}
	for _, c := range []struct {
		proofs   []proof.Delivery
		accepted bool
		review   int
	}{
		{[]proof.Delivery{accepted, held, dismissed}, true, 2},
		{[]proof.Delivery{accepted}, true, 0},
		{[]proof.Delivery{held, dismissed}, false, 2},
	} {
		g := onTheRoad()
		g.proofs = c.proofs
		whole, err := g.page().Whole(t.Context(), g.load)
		if err != nil || (whole.Proof != nil) != c.accepted || len(whole.ToReview) != c.review {
			t.Errorf("of %d: %+v and %+v, %v", len(c.proofs), whole.Proof, whole.ToReview, err)
		}
		if c.accepted && whole.Proof.ID != accepted.ID {
			t.Errorf("accepted %+v", whole.Proof)
		}
	}
}

func TestWholeFails(t *testing.T) {
	for _, what := range []string{
		"person", "LastSync", "Vehicle", "ListShipmentEvents", "LastSeen", "Deliveries", "ListShipmentDocuments", "ListShipmentCharges",
	} {
		g := onTheRoad()
		g.fails[what] = errDown
		if _, err := g.page().Whole(t.Context(), g.load); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", what, err)
		}
	}
}

func TestWaybill(t *testing.T) {
	g := onTheRoad()
	paper, err := g.page().Waybill(t.Context(), g.load)
	if err != nil || paper.Company.Name != "Selam" || paper.Driver.Name != "Abebe" || paper.Vehicle.ID != g.truck {
		t.Errorf("the waybill: %+v, %v", paper, err)
	}
	for _, what := range []string{"company", "Vehicle"} {
		g := onTheRoad()
		g.fails[what] = errDown
		if _, err := g.page().Waybill(t.Context(), g.load); !errors.Is(err, errDown) {
			t.Errorf("without the %s: %v", what, err)
		}
	}
}

func TestDriverNames(t *testing.T) {
	g := onTheRoad()
	names, err := g.page().DriverNames(t.Context(), g.load.TenantID)
	if err != nil || len(names) != 2 || names[g.driver] != "Abebe" {
		t.Errorf("named %v, %v", names, err)
	}
	g.fails["DriverNames"] = errDown
	if _, err := g.page().DriverNames(t.Context(), g.load.TenantID); !errors.Is(err, errDown) {
		t.Errorf("without them: %v", err)
	}
}

func TestWholeStages(t *testing.T) {
	g := onTheRoad()
	hoursAgo := func(status string) string {
		whole, err := g.page().Whole(t.Context(), g.load)
		if err != nil {
			t.Fatal(err)
		}
		whole.Status = status
		var out []string
		for _, s := range whole.Stages() {
			if s.Done {
				out = append(out, now.Sub(*s.At).String())
			}
		}
		return strings.Join(out, " ")
	}
	// It left when it first did: a delay, and the end of one, are part of the way.
	if got := hoursAgo(domain.StatusDelayed); got != "5h0m0s 4h0m0s 3h0m0s" {
		t.Errorf("reached its stages %s ago", got)
	}
	// What the driver's phone says of when goes before when we heard of it.
	g.load.PickedUpAt, g.load.ActualDelivery = new(now.Add(-210*time.Minute)), new(now.Add(-10*time.Minute))
	if got := hoursAgo(domain.StatusDelivered); got != "5h0m0s 4h0m0s 3h30m0s 10m0s" {
		t.Errorf("reached its stages %s ago", got)
	}
}
