package app

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

func booking() domain.Booking {
	return domain.Booking{
		Origin:      domain.Place{Town: "Addis Ababa", Address: "Kality, gate 3"},
		Destination: domain.Place{Town: "Hawassa"},
		Customer:    domain.Party{Name: "Sidama Coffee", Phone: "0913220011"},
		Cargo:       domain.Cargo{WeightKg: 9000, Pieces: 120, Unit: "bags"},
	}
}

// refusal is what a use case refused, which it must have said why.
func refusal(t *testing.T, err error) *apperror.Error {
	t.Helper()
	refused, ok := apperror.As(err)
	if !ok {
		t.Fatalf("got %v, want a refusal", err)
	}
	return refused
}

func TestBook(t *testing.T) {
	p := waiting()
	p.hours = slices.Repeat([]float64{7}, 20)
	sh, err := p.dispatch().Book(t.Context(), p.office(), booking(), Crew{})
	if err != nil || !p.committed {
		t.Fatalf("booked: %v", err)
	}
	if sh.TenantID != p.company.ID || sh.Status != domain.StatusPending || sh.DriverID != nil || sh.CreatedBy == nil ||
		*sh.DestinationCity != "Hawassa" || *sh.CargoWeight != 9000 || *sh.CargoPieces != 120 || sh.ConsigneeName != nil {
		t.Errorf("the load: %+v", sh)
	}
	// Its number has the day it is where the company is.
	if !strings.HasPrefix(sh.TrackingNumber, "ET-20261230-") {
		t.Errorf("its number: %s", sh.TrackingNumber)
	}
	if want := now.Add(7 * time.Hour); sh.EtaManual || !sh.EstimatedDelivery.Equal(want) {
		t.Errorf("expected at %v, as the last trips went it is %v", sh.EstimatedDelivery, want)
	}
	if got := p.types(); !slices.Equal(got, []string{"created"}) {
		t.Fatalf("its history: %v", got)
	}
	if c := p.happened[0]; !c.Public || c.To != domain.StatusPending || c.OccurredAt.Before(now) || c.Company.ID != p.company.ID {
		t.Errorf("what happened: %+v", c)
	}
}

func TestBookForDriver(t *testing.T) {
	p := waiting()
	b := booking()
	b.Receiver, b.Due = domain.Party{Name: "Hana", Phone: "0922000000"}, new(now.Add(48*time.Hour))
	sh, err := p.dispatch().Book(t.Context(), p.office(), b, p.crew())
	if err != nil {
		t.Fatal(err)
	}
	if sh.Status != domain.StatusAssigned || *sh.DriverID != p.driver.ID || *sh.VehicleID != p.vehicle.ID ||
		*sh.ConsigneeName != "Hana" || !sh.EtaManual || !sh.EstimatedDelivery.Equal(*b.Due) {
		t.Errorf("the load: %+v", sh)
	}
	if got := p.types(); !slices.Equal(got, []string{"created", "assigned"}) {
		t.Fatalf("its history: %v", got)
	}
	if c := p.happened[1]; c.DriverID != p.driver.ID || !c.NewDriver || !c.Public {
		t.Errorf("what the driver is told: %+v", c)
	}
	if first, then := p.happened[0].OccurredAt, p.happened[1].OccurredAt; !then.After(first) {
		t.Errorf("booked at %v and assigned at %v: the history can't tell which came first", first, then)
	}
	// Two loads given at once are counted one after the other.
	if held, counted := slices.Index(p.ran, "HoldDriver"), slices.Index(p.ran, "CountActiveShipmentsByDriver"); held > counted {
		t.Errorf("the driver's loads were counted before the driver was held: %v", p.ran)
	}
	if slices.Contains(p.ran, "RouteTransitHours") {
		t.Error("the time the office gave was estimated")
	}
}

func TestBookRefused(t *testing.T) {
	p := waiting()
	b := booking()
	b.Customer.Phone = ""
	if _, err := p.dispatch().Book(t.Context(), p.office(), b, Crew{}); refusal(t, err).Field != "customer_phone" {
		t.Errorf("no number: %v", err)
	}
	if len(p.ran) != 0 {
		t.Errorf("a booking that can't be was looked into: %v", p.ran)
	}
	p.standing = unpaid
	if _, err := p.dispatch().Book(t.Context(), p.office(), booking(), Crew{}); !errors.Is(err, unpaid) || p.committed {
		t.Errorf("a company that hasn't paid: %v", err)
	}
}

// TestWhoCanCarry: a load goes to a driver who may take it, in a vehicle that can.
func TestWhoCanCarry(t *testing.T) {
	yesterday := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		change      func(*played)
		crew        func(*played) Crew
		field, says string
	}{
		"nobody we know": {crew: func(*played) Crew { return Crew{DriverID: uuid.NewString()} }, field: "driver_id", says: "Choose a driver."},
		"no ID":          {crew: func(*played) Crew { return Crew{DriverID: "Abebe"} }, field: "driver_id", says: "Choose a driver."},
		"left":           {change: func(p *played) { p.driver.Active = false }, field: "driver_id", says: "Abebe is deactivated."},
		"no licence":     {change: func(p *played) { p.driver.LicenceUntil = &yesterday }, field: "driver_id", says: "licence"},
		"full":           {change: func(p *played) { p.loads = 2 }, field: "driver_id", says: "already has 2 active"},
		"no such vehicle": {crew: func(p *played) Crew { return Crew{p.driver.ID.String(), uuid.NewString()} },
			field: "vehicle_id", says: "Choose a vehicle."},
		"a plate": {crew: func(p *played) Crew { return Crew{p.driver.ID.String(), "3-A1 AA"} },
			field: "vehicle_id", says: "Choose a vehicle."},
		"too heavy": {change: func(p *played) { p.aboard.WeightKg = 7000 }, crew: func(p *played) Crew {
			return Crew{p.driver.ID.String(), p.vehicle.ID.String()}
		}, field: "vehicle_id", says: "11,000 kg"},
		"another's trip": {change: func(p *played) { p.aboard.OtherDriver = "Hana" }, crew: func(p *played) Crew {
			return Crew{p.driver.ID.String(), p.vehicle.ID.String()}
		}, field: "vehicle_id", says: "Hana's trip"},
	} {
		t.Run(name, func(t *testing.T) {
			p := waiting()
			if c.change != nil {
				c.change(p)
			}
			crew := p.crew()
			if c.crew != nil {
				crew = c.crew(p)
			}
			_, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, crew)
			if refused := refusal(t, err); refused.Field != c.field || !strings.Contains(refused.Message, c.says) {
				t.Errorf("%s: %s, want %s: %s", refused.Field, refused.Message, c.field, c.says)
			}
			if p.committed || len(p.happened) != 0 {
				t.Error("it was given all the same")
			}
		})
	}
}

// TestUsualVehicleLeftBehind: a driver whose own vehicle can't take the load is
// still given it.
func TestUsualVehicleLeftBehind(t *testing.T) {
	for name, change := range map[string]func(*played){
		"out of service": func(p *played) { p.vehicle.InService = false },
		"too heavy":      func(p *played) { p.vehicle.CapacityKg = 1000 },
		"sold":           func(p *played) { p.vehicle.ID = uuid.New() },
		"none":           func(p *played) { p.driver.VehicleID = nil },
	} {
		p := waiting()
		change(p)
		sh, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew())
		if err != nil || sh.VehicleID != nil || *sh.DriverID != p.driver.ID {
			t.Errorf("%s: %+v, %v", name, sh, err)
		}
	}
}

func TestAssign(t *testing.T) {
	p := waiting()
	sh, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, versions.Expected{3}, p.crew())
	if err != nil || sh.Status != domain.StatusAssigned || *sh.DriverID != p.driver.ID || sh.Version != 4 {
		t.Fatalf("given: %+v, %v", sh, err)
	}
	c := p.happened[0]
	if c.Type != "assigned" || c.From != domain.StatusPending || !c.Public || !c.NewDriver || c.PreviousDriverID != uuid.Nil ||
		c.Details["vehicle"] != "3-A1 AA" {
		t.Errorf("what happened: %+v", c)
	}

	if _, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew()); err != nil || len(p.happened) != 1 {
		t.Errorf("given again: %v, %v", p.types(), err)
	}
	if _, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, versions.Expected{3}, p.crew()); !errors.Is(err, versions.ErrMismatch) {
		t.Errorf("from a copy that isn't current: %v", err)
	}
	if _, err := p.dispatch().Assign(t.Context(), p.office(), uuid.New(), nil, p.crew()); !errors.Is(err, shipments.ErrNoShipment) {
		t.Errorf("no such load: %v", err)
	}
	p.load.Status = domain.StatusDelivered
	if _, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew()); refusal(t, err).Kind != apperror.KindConflict {
		t.Errorf("delivered: %v", err)
	}
}

// TestHandOver: a load on the road goes on with another driver, also in a company
// that hasn't paid, which may finish what it took on.
func TestHandOver(t *testing.T) {
	p := given(domain.StatusInTransit)
	before := uuid.New()
	p.load.DriverID, p.standing = &before, unpaid
	sh, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew())
	if err != nil || sh.Status != domain.StatusInTransit || *sh.DriverID != p.driver.ID {
		t.Fatalf("handed over: %+v, %v", sh, err)
	}
	if c := p.happened[0]; c.PreviousDriverID != before || !c.NewDriver || c.Public {
		t.Errorf("what happened: %+v", c)
	}

	p = waiting()
	p.standing = unpaid
	if _, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew()); !errors.Is(err, unpaid) {
		t.Errorf("new work: %v", err)
	}
}

// TestAnotherVehicle: the load a driver has doesn't count against them, and a
// change of vehicle alone isn't news to them.
func TestAnotherVehicle(t *testing.T) {
	p := given(domain.StatusAssigned)
	p.loads, p.load.VehicleID = 2, nil
	if _, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew()); err != nil {
		t.Fatal(err)
	}
	if c := p.happened[0]; c.NewDriver || c.PreviousDriverID != uuid.Nil {
		t.Errorf("what happened: %+v", c)
	}
}

func TestUnassign(t *testing.T) {
	p := given(domain.StatusAssigned)
	sh, err := p.dispatch().Unassign(t.Context(), p.office(), p.load.ID, versions.Expected{3})
	if err != nil || sh.Status != domain.StatusPending || sh.DriverID != nil || sh.VehicleID != nil {
		t.Fatalf("taken off: %+v, %v", sh, err)
	}
	if c := p.happened[0]; c.Type != "unassigned" || c.PreviousDriverID != p.driver.ID || c.Public {
		t.Errorf("what happened: %+v", c)
	}
	if _, err := p.dispatch().Unassign(t.Context(), p.office(), p.load.ID, nil); err != nil || len(p.happened) != 1 {
		t.Errorf("with no driver: %v, %v", p.types(), err)
	}
	p = given(domain.StatusInTransit)
	if _, err := p.dispatch().Unassign(t.Context(), p.office(), p.load.ID, nil); refusal(t, err).Kind != apperror.KindConflict {
		t.Errorf("on the road: %v", err)
	}
}

func TestAssignMany(t *testing.T) {
	p := waiting()
	gone := uuid.New()
	got, err := p.dispatch().AssignMany(t.Context(), p.office(), []uuid.UUID{p.load.ID, gone}, p.crew())
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got[0].Refused != nil || got[0].TrackingNumber != p.load.TrackingNumber {
		t.Errorf("the first: %+v", got[0])
	}
	if got[1].ID != gone || got[1].TrackingNumber != "" || !errors.Is(got[1].Refused, shipments.ErrNoShipment) {
		t.Errorf("one that isn't there: %+v", got[1])
	}
	p.load.Status = domain.StatusCancelled
	got, err = p.dispatch().AssignMany(t.Context(), p.office(), []uuid.UUID{p.load.ID}, p.crew())
	if err != nil || got[0].Refused == nil || got[0].TrackingNumber == "" {
		t.Errorf("one that can't be: %+v, %v", got, err)
	}
	for field, ask := range map[string]struct {
		ids  []uuid.UUID
		crew Crew
	}{
		"shipment_ids": {nil, p.crew()},
		"driver_id":    {[]uuid.UUID{p.load.ID}, Crew{}},
	} {
		if _, err := p.dispatch().AssignMany(t.Context(), p.office(), ask.ids, ask.crew); refusal(t, err).Field != field {
			t.Errorf("without %s: %v", field, err)
		}
	}
	_, err = p.dispatch().AssignMany(t.Context(), p.office(), make([]uuid.UUID, maxAtOnce+1), p.crew())
	if !strings.Contains(refusal(t, err).Message, "at most 50") {
		t.Errorf("too many: %v", err)
	}
}

func TestReopen(t *testing.T) {
	p := given(domain.StatusCancelled)
	sh, err := p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, versions.Expected{3})
	if err != nil || sh.Status != domain.StatusAssigned || *sh.DriverID != p.driver.ID || sh.StatusChangedAt == nil {
		t.Fatalf("with its driver: %+v, %v", sh, err)
	}
	if c := p.happened[0]; len(p.happened) != 1 || c.Note != "Reopened" || c.DriverID != p.driver.ID || !c.VisibleToDriver {
		t.Errorf("what happened: %+v", p.happened)
	}

	p = given(domain.StatusCancelled)
	p.driver.Active = false
	sh, err = p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, nil)
	if err != nil || sh.Status != domain.StatusPending || sh.DriverID != nil {
		t.Fatalf("its driver has left: %+v, %v", sh, err)
	}
	if got := p.types(); !slices.Equal(got, []string{"status_changed", "unassigned"}) {
		t.Fatalf("what happened: %v", got)
	}
	if c := p.happened[1]; c.PreviousDriverID != p.driver.ID || !strings.HasSuffix(c.Note, "Abebe is deactivated.") {
		t.Errorf("why: %+v", c)
	}

	p = waiting()
	p.load.Status = domain.StatusCancelled
	if sh, err := p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, nil); err != nil || sh.Status != domain.StatusPending {
		t.Errorf("one that had no driver: %+v, %v", sh, err)
	}
}

func TestReopenRefused(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*played)
		want   error
	}{
		"not cancelled": {func(p *played) { p.load.Status = domain.StatusDelivered }, nil},
		"details gone":  {func(p *played) { p.load.AnonymisedAt = &now }, shipments.ErrAnonymised},
		"not paid":      {func(p *played) { p.standing = unpaid }, unpaid},
		"another copy":  {func(p *played) { p.load.Version = 9 }, versions.ErrMismatch},
	} {
		p := given(domain.StatusCancelled)
		c.change(p)
		_, err := p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, versions.Expected{3})
		if refused := refusal(t, err); c.want != nil && !errors.Is(refused, c.want) || p.committed {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestFind(t *testing.T) {
	p := waiting()
	for name, c := range map[string]struct {
		company uuid.UUID
		ref     string
		found   bool
	}{
		"by its ID":     {p.company.ID, p.load.ID.String(), true},
		"by its number": {p.company.ID, " et-20261201-aaaaaaaaaa ", true},
		"another":       {p.company.ID, "ET-1", false},
		"another's":     {uuid.New(), p.load.TrackingNumber, false},
	} {
		sh, err := p.dispatch().Find(t.Context(), c.company, c.ref)
		if c.found && (err != nil || sh.ID != p.load.ID) || !c.found && !errors.Is(err, shipments.ErrNoShipment) {
			t.Errorf("%s: %+v, %v", name, sh.TrackingNumber, err)
		}
	}
}

func TestOptions(t *testing.T) {
	p := waiting()
	p.loads = 2
	got, err := p.dispatch().Options(t.Context(), p.company.ID, uuid.Nil)
	if err != nil || got.Company.ID != p.company.ID || len(got.Vehicles) != 1 || len(got.Drivers) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got.Drivers[0].CannotTake != domain.CannotTakeLimit || got.Drivers[0].Name != "Abebe" {
		t.Errorf("a driver with all they may have: %+v", got.Drivers[0])
	}
	p.driver.LicenceUntil = new(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	if got, err = p.dispatch().Options(t.Context(), p.company.ID, uuid.Nil); err != nil || got.Drivers[0].CannotTake != domain.CannotTakeLicence {
		t.Errorf("a licence that ran out yesterday: %+v, %v", got.Drivers, err)
	}
	p.load.DriverID = &p.driver.ID
	if got, err = p.dispatch().Options(t.Context(), p.company.ID, p.load.ID); err != nil || got.Drivers[0].CannotTake != "" {
		t.Errorf("whoever has the load may keep it: %+v, %v", got.Drivers, err)
	}
	if _, err := p.dispatch().Options(t.Context(), p.company.ID, uuid.New()); !errors.Is(err, shipments.ErrNoShipment) {
		t.Errorf("for no such load: %v", err)
	}
	if company, err := p.dispatch().Company(t.Context(), p.company.ID); err != nil || company.ID != p.company.ID {
		t.Errorf("the company: %+v, %v", company, err)
	}
}

func TestEstimate(t *testing.T) {
	p := waiting()
	e, err := p.dispatch().Estimate(t.Context(), p.company.ID, "addis ababa", "Adama", "2026-12-31T08:00:00+03:00")
	if err != nil || e.FromHistory || e.RoadKM == 0 || !e.Leaves.Equal(time.Date(2026, 12, 31, 5, 0, 0, 0, time.UTC)) {
		t.Errorf("by the distance: %+v, %v", e, err)
	}
	p.hours = slices.Repeat([]float64{5}, 20)
	for _, leaves := range []string{"", "2026-01-01T08:00:00+03:00"} {
		if e, err := p.dispatch().Estimate(t.Context(), p.company.ID, "Addis Ababa", "Adama", leaves); err != nil ||
			!e.FromHistory || e.Hours != 5 || !e.Leaves.Truncate(time.Second).Equal(now) {
			t.Errorf("by their own trips, leaving at %q: %+v, %v", leaves, e, err)
		}
	}
	_, err = p.dispatch().Estimate(t.Context(), p.company.ID, "Atlantis", "", "tomorrow")
	if got := slices.Sorted(maps.Keys(refusal(t, err).Fields)); !slices.Equal(got, []string{"from", "pickup", "to"}) {
		t.Errorf("it names %v", got)
	}
}
