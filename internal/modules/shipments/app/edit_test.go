package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/versions"
)

func (p *played) edit(t *testing.T, apply func(*domain.Booking)) (shipments.Shipment, error) {
	t.Helper()
	return p.dispatch().Edit(t.Context(), p.office(), Edit{ID: p.load.ID, Apply: apply})
}

// TestEditNothing: a load booked again as it was is the load it was, whatever it
// has, and nothing is said to have happened.
func TestEditNothing(t *testing.T) {
	town, _ := geo.Lookup("Addis Ababa")
	for name, change := range map[string]func(*played){
		"as few details as there can be": func(p *played) {
			p.load.CargoDescription, p.load.CargoWeight, p.load.CargoValueSantim = nil, nil, 0
		},
		"on the map, with all there is": func(p *played) {
			p.load.DestinationPrecise, p.load.EtaManual = true, true
			p.load.PlannedPickupAt = new(now.Add(time.Hour))
			p.load.ConsigneeName, p.load.ConsigneePhone = new("Hana"), new("0922000000")
			p.load.CargoPieces, p.load.CargoUnit, p.load.SpecialInstructions = new(int32(40)), new("bags"), new("Call first")
		},
		"late": func(p *played) {
			p.load.EtaManual, p.load.EstimatedDelivery = true, new(now.AddDate(0, 0, -3))
		},
		"from the middle of its town": func(p *played) { p.load.OriginLat, p.load.OriginLng = &town.Lat, &town.Lng },
	} {
		t.Run(name, func(t *testing.T) {
			p := given(domain.StatusAssigned)
			change(p)
			was := p.load
			got, err := p.edit(t, func(*domain.Booking) {})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.happened) != 0 {
				t.Errorf("it is said that %v changed", p.happened[0].Details)
			}
			if got.DestinationPrecise != was.DestinationPrecise || got.EtaManual != was.EtaManual ||
				!got.EstimatedDelivery.Equal(*was.EstimatedDelivery) || *got.OriginLat != *was.OriginLat {
				t.Errorf("it became %+v, from %+v", got, was)
			}
		})
	}
}

func TestEdit(t *testing.T) {
	p := given(domain.StatusAssigned)
	got, err := p.edit(t, func(b *domain.Booking) {
		b.Destination, b.Customer.Name = domain.Place{Town: "Hawassa"}, "Sidama Coffee"
	})
	if err != nil || *got.DestinationCity != "Hawassa" || got.DestinationAddress != "Hawassa" || got.DestinationPrecise {
		t.Fatalf("%+v, %v", got, err)
	}
	if got.EstimatedDelivery.Equal(now.Add(30 * time.Hour)) {
		t.Error("it goes elsewhere, and is expected when it was")
	}
	c := p.happened[0]
	if fields, _ := c.Details["fields"].([]string); !slices.Equal(fields, []string{"destination", "customer name", "ETA"}) {
		t.Errorf("what changed: %v", c.Details)
	}
	if !c.VisibleToDriver || c.DriverID != p.driver.ID || !strings.HasPrefix(c.Note, "Shipment details updated: destination") {
		t.Errorf("what the driver is told: %+v", c)
	}
}

// TestEditQuietly: a driver isn't troubled with what is no concern of theirs.
func TestEditQuietly(t *testing.T) {
	p := given(domain.StatusAssigned)
	due := now.Add(72 * time.Hour)
	got, err := p.edit(t, func(b *domain.Booking) { b.Cargo.Value, b.Due = "2,000", &due })
	if err != nil || got.CargoValueSantim != 200_000 || !got.EtaManual || !got.EstimatedDelivery.Equal(due) {
		t.Fatalf("%+v, %v", got, err)
	}
	if c := p.happened[0]; c.VisibleToDriver || c.Note != "" {
		t.Errorf("the driver was told: %+v", c)
	}
}

// TestEstimatedAgain: a time that the office gave and takes back is estimated,
// from when the load left if it has.
func TestEstimatedAgain(t *testing.T) {
	left := now.Add(-2 * time.Hour)
	for name, c := range map[string]struct {
		change func(*played)
		want   time.Time
	}{
		"not left yet": {func(*played) {}, now.Add(5 * time.Hour)},
		"on the road":  {func(p *played) { p.load.Status, p.load.PickedUpAt = domain.StatusInTransit, &left }, left.Add(5 * time.Hour)},
	} {
		p := given(domain.StatusAssigned)
		p.hours, p.load.EtaManual = slices.Repeat([]float64{5}, 20), true
		c.change(p)
		got, err := p.edit(t, func(b *domain.Booking) { b.Due = nil })
		if err != nil || got.EtaManual || !got.EstimatedDelivery.Equal(c.want) {
			t.Errorf("%s: expected at %v (%v), want %v", name, got.EstimatedDelivery, err, c.want)
		}
	}
}

func TestEditRefused(t *testing.T) {
	p := given(domain.StatusDelivered)
	if _, err := p.edit(t, func(*domain.Booking) {}); refusal(t, err).Message != "A delivered shipment can't be edited." {
		t.Errorf("delivered: %v", err)
	}
	p = waiting()
	if _, err := p.edit(t, func(b *domain.Booking) { b.Customer.Name = "" }); refusal(t, err).Field != "customer_name" || p.committed {
		t.Errorf("no name: %v", err)
	}
	_, err := p.dispatch().Edit(t.Context(), p.office(), Edit{ID: p.load.ID, Expected: versions.Expected{2}})
	if !errors.Is(err, versions.ErrMismatch) {
		t.Errorf("from a copy that isn't current: %v", err)
	}
}

const file = "Origin,Destination,Customer,Customer phone\n" +
	"Addis Ababa,Adama,Abyssinia Traders,0911223344\n" +
	"Adama,Hawassa,Sidama Coffee,0913220011\n"

func TestBookImport(t *testing.T) {
	p := waiting()
	got, err := p.dispatch().BookImport(t.Context(), p.office(), []byte(file))
	if err != nil || len(got) != 2 || got[0].CustomerName != "Abyssinia Traders" || *got[1].DestinationCity != "Hawassa" {
		t.Fatalf("%+v, %v", got, err)
	}
	if !slices.Equal(p.types(), []string{"created", "created"}) || len(p.audited) != 1 || p.audited[0].Action != "shipments_imported" {
		t.Errorf("recorded: %v, %+v", p.types(), p.audited)
	}
	// Every row is written with its company, which is read once for them all
	// (docs/audit-2026-11-19.md, D9).
	reads := 0
	for _, what := range p.ran {
		if what == "Company" {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("read the company %d times for two rows: %v", reads, p.ran)
	}

	p = waiting()
	_, err = p.dispatch().BookImport(t.Context(), p.office(), []byte(file+"Adama,Atlantis,Hana,0922000000\n"))
	if refusal(t, err).Field != "file" || len(p.ran) != 0 {
		t.Errorf("one bad row books none: %v, %v", err, p.ran)
	}
	if _, err = p.dispatch().BookImport(t.Context(), p.office(), nil); refusal(t, err).Kind != apperror.KindInvalid {
		t.Errorf("no file: %v", err)
	}
	p.standing = unpaid
	if _, err = p.dispatch().BookImport(t.Context(), p.office(), []byte(file)); !errors.Is(err, unpaid) || p.committed {
		t.Errorf("a company that hasn't paid: %v", err)
	}
}

// TestLeftUndone: when any step fails, the caller is told, and nothing of a
// change is stored.
func TestLeftUndone(t *testing.T) {
	for name, c := range map[string]struct {
		load func() *played
		do   func(p *played) error
	}{
		"book": {waiting, func(p *played) error {
			_, err := p.dispatch().Book(t.Context(), p.office(), booking(), Crew{p.driver.ID.String(), p.vehicle.ID.String()})
			return err
		}},
		"edit": {waiting, func(p *played) error {
			_, err := p.edit(t, func(b *domain.Booking) { b.Destination.Town = "Hawassa" })
			return err
		}},
		"assign": {waiting, func(p *played) error {
			_, err := p.dispatch().Assign(t.Context(), p.office(), p.load.ID, nil, p.crew())
			return err
		}},
		"unassign": {func() *played { return given(domain.StatusAssigned) }, func(p *played) error {
			_, err := p.dispatch().Unassign(t.Context(), p.office(), p.load.ID, nil)
			return err
		}},
		"assign many": {waiting, func(p *played) error {
			_, err := p.dispatch().AssignMany(t.Context(), p.office(), []uuid.UUID{p.load.ID}, p.crew())
			return err
		}},
		"reopen": {func() *played { return given(domain.StatusCancelled) }, func(p *played) error {
			_, err := p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, nil)
			return err
		}},
		"reopen without the driver": {func() *played {
			p := given(domain.StatusCancelled)
			p.driver.Active = false
			return p
		}, func(p *played) error {
			_, err := p.dispatch().Reopen(t.Context(), p.office(), p.load.ID, nil)
			return err
		}},
		"import": {waiting, func(p *played) error {
			_, err := p.dispatch().BookImport(t.Context(), p.office(), []byte(file))
			return err
		}},
		"depart": {func() *played { return since(domain.StatusAssigned) }, func(p *played) error {
			_, err := p.moves().Change(t.Context(), p.theDriver("app"), p.load.ID, nil, phoned("in_transit", 0))
			return err
		}},
		"deliver": {func() *played { return since(domain.StatusArrived) }, func(p *played) error {
			_, err := p.moves().Change(t.Context(), p.office(), p.load.ID, nil, shipments.StatusChange{Status: "delivered"})
			return err
		}},
		"tell of another delay": {func() *played { return since(domain.StatusDelayed) }, func(p *played) error {
			_, err := p.moves().Change(t.Context(), p.office(), p.load.ID, nil, shipments.StatusChange{Status: "delayed", Reason: "weather"})
			return err
		}},
		"date a texted move": {func() *played {
			p := since(domain.StatusDelayed)
			p.texted, p.told = true, &store.ShipmentEvent{OccurredAt: *p.load.StatusChangedAt}
			return p
		}, func(p *played) error {
			asked := phoned("delayed", 3*time.Hour)
			asked.Reason = "weather"
			_, err := p.moves().Change(t.Context(), p.theDriver("app"), p.load.ID, nil, asked)
			return err
		}},
		"date a texted departure": {func() *played {
			p := since(domain.StatusArrived)
			p.texted, p.told, p.load.PickedUpAt = true, &store.ShipmentEvent{}, &now
			return p
		}, func(p *played) error {
			_, err := p.moves().Change(t.Context(), p.theDriver("app"), p.load.ID, nil, phoned("in_transit", 3*time.Hour))
			return err
		}},
		"cancel": {waiting, func(p *played) error {
			_, err := p.moves().Cancel(t.Context(), p.office(), p.load.ID, nil, "duplicate", "")
			return err
		}},
		"options": {waiting, func(p *played) error {
			_, err := p.dispatch().Options(t.Context(), p.company.ID, p.load.ID)
			return err
		}},
		"estimate": {waiting, func(p *played) error {
			_, err := p.dispatch().Estimate(t.Context(), p.company.ID, "Adama", "Hawassa", "")
			return err
		}},
	} {
		all := c.load()
		if err := c.do(all); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		leftUndone(t, name, all.ran, func(fails map[string]error) (bool, error) {
			p := c.load()
			p.fails = fails
			err := c.do(p)
			return p.committed, err
		})
	}
}

// leftUndone checks a change with each of its steps failing in turn. do makes it,
// and says whether anything was stored.
func leftUndone(t *testing.T, name string, steps []string, do func(fails map[string]error) (bool, error)) {
	t.Helper()
	for _, step := range steps {
		stored, err := do(map[string]error{step: errLost})
		if !errors.Is(err, errLost) {
			t.Errorf("%s, when %s fails: %v", name, step, err)
		}
		if stored {
			t.Errorf("%s, when %s fails: stored all the same", name, step)
		}
	}
}
