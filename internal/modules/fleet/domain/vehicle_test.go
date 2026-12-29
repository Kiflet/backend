package domain

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// dayOn is a day as it is stored.
func dayOn(y int, m time.Month, d int) *time.Time {
	return new(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

func TestCheckVehicle(t *testing.T) {
	got, err := Details{
		Plate: "  3-a  12345 aa ", Type: "tanker", CapacityKg: 12000, InService: true, InsuredUntil: "2026-12-02",
	}.Check()
	if err != nil {
		t.Fatal(err)
	}
	if got.Plate != "3-A 12345 AA" || got.Type != Tanker || got.CapacityKg != 12000 || !got.InService {
		t.Errorf("checked: %+v", got)
	}
	if FormatDay(got.InsuredUntil) != "2 Dec 2026" || got.InspectionDue != nil {
		t.Errorf("papers: %v and %v", got.InsuredUntil, got.InspectionDue)
	}
}

func TestCheckVehicleNamesWhatIsWrong(t *testing.T) {
	good := Details{Plate: "3-A12345 AA", InService: true}
	if _, err := good.Check(); err != nil {
		t.Fatalf("only a plate: %v", err)
	}
	for name, tt := range map[string]struct {
		change func(*Details)
		want   []string // the fields named
	}{
		"no plate":          {func(d *Details) { d.Plate = "  " }, []string{"plate"}},
		"a long plate":      {func(d *Details) { d.Plate = strings.Repeat("ሀ", 21) }, []string{"plate"}},
		"an unknown type":   {func(d *Details) { d.Type = "rocket" }, []string{"type"}},
		"too heavy":         {func(d *Details) { d.CapacityKg = 100_001 }, []string{"capacity_kg"}},
		"a negative weight": {func(d *Details) { d.CapacityKg = -1 }, []string{"capacity_kg"}},
		"a day written out": {func(d *Details) { d.InsuredUntil = "2.12.2026" }, []string{"insurance_expires_on"}},
		"a day long ago":    {func(d *Details) { d.InspectionDue = "1999-01-01" }, []string{"inspection_due_on"}},
		"everything at once": {func(d *Details) {
			*d = Details{Type: "rocket", CapacityKg: -1, InsuredUntil: "soon", InspectionDue: "x"}
		}, []string{"capacity_kg", "inspection_due_on", "insurance_expires_on", "plate", "type"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := good
			tt.change(&d)
			_, err := d.Check()
			e, ok := apperror.As(err)
			if !ok {
				t.Fatalf("got %v", err)
			}
			if got := slices.Sorted(maps.Keys(e.FieldMessages())); !slices.Equal(got, tt.want) {
				t.Errorf("named %v, want %v", got, tt.want)
			}
		})
	}
}

// TestDetailsOfAVehicle: a vehicle's own details describe it, so a change to
// one of them leaves the rest.
func TestDetailsOfAVehicle(t *testing.T) {
	for _, v := range []Vehicle{
		{Plate: "3-A12345 AA"},
		{Plate: "3-A12345 AA", Type: Van, CapacityKg: 750.5, InService: true, InsuredUntil: dayOn(2027, time.March, 1), InspectionDue: dayOn(2026, time.December, 31)},
	} {
		got, err := v.Details().Check()
		if err != nil {
			t.Fatal(err)
		}
		if got.Details() != v.Details() {
			t.Errorf("got %+v, want %+v", got, v)
		}
	}
}
