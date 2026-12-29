package domain

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

const headings = "Origin,Destination,Customer,Customer phone"

func read(t *testing.T, file string) (Import, error) {
	t.Helper()
	return ReadImport([]byte(file), time.FixedZone("EAT", 3*60*60), now)
}

func TestReadImport(t *testing.T) {
	got, err := read(t, byteOrderMark+"from;TO;customer_name;Customer Phone;weight;pieces;priority;Pickup;Due;Our ref;\r\n"+
		"Addis Ababa;Hawassa;Abyssinia Traders;0911223344;10,000;200 bags;Urgent;30/12/2026 08:30;2027-01-02;A-17;\r\n"+
		";;;;;;;;;;;extra\r\n"+
		"Adama;Atlantis;Sidama Coffee;0911223344;heavy;;;tomorrow;;A-18\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 2 || got.Bad != 1 || !slices.Equal(got.Ignored, []string{"Our ref"}) {
		t.Fatalf("read %d rows, %d bad, without %q", len(got.Rows), got.Bad, got.Ignored)
	}
	first := got.Rows[0].Details
	if got.Rows[0].Line != 2 || first.Destination.Town != "Hawassa" || first.Priority != PriorityUrgent ||
		first.Goods != (Goods{WeightKg: 10_000, Pieces: 200, Unit: "bags"}) {
		t.Errorf("the first row: %+v", got.Rows[0])
	}
	if want := time.Date(2026, 12, 30, 5, 30, 0, 0, time.UTC); !first.Pickup.Equal(want) {
		t.Errorf("collected at %v, want %v", first.Pickup, want)
	}
	if want := time.Date(2027, 1, 1, 21, 0, 0, 0, time.UTC); !first.Due.Equal(want) {
		t.Errorf("due at %v, want %v", first.Due, want)
	}
	// Line 3 had nothing in it. What couldn't be read is said once.
	var columns []string
	for _, p := range got.Rows[1].Problems {
		columns = append(columns, p.Column)
	}
	if want := []string{"Weight (kg)", "Pickup", "Destination"}; got.Rows[1].Line != 4 || !slices.Equal(columns, want) {
		t.Errorf("line %d has problems with %q, want %q", got.Rows[1].Line, columns, want)
	}
}

func TestReadImportRefuses(t *testing.T) {
	row := "\nAddis Ababa,Adama,Abyssinia Traders,0911223344"
	for name, c := range map[string]struct{ file, says string }{
		"nothing":        {"", "is empty"},
		"no shipments":   {headings + "\n", "no shipments under them"},
		"other headings": {"Origin,To\n", "these are missing: Customer, Customer phone."},
		"too many":       {headings + strings.Repeat(row, MaxImportRows+1), "at most 200 shipments. Split"},
		"too large":      {strings.Repeat("x", MaxImportBytes+1), "too large"},
	} {
		_, err := read(t, c.file)
		if e, ok := apperror.As(err); !ok || e.Field != "file" || !strings.Contains(e.Message, c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
	if got, err := read(t, headings+strings.Repeat(row, MaxImportRows)); err != nil || len(got.Rows) != MaxImportRows {
		t.Errorf("as many as there may be: %d, %v", len(got.Rows), err)
	}
}

// TestImportColumns: every column can be read, under its own name and every
// other it goes by, none of which is another's; and what a booking's check finds
// at fault is a column's.
func TestImportColumns(t *testing.T) {
	names, fields := map[string]string{}, map[string]bool{}
	for _, c := range ImportColumns() {
		for _, name := range append([]string{plain(c.Name)}, c.aliases...) {
			if other, taken := names[name]; taken {
				t.Errorf("%q is both %s and %s", name, other, c.Name)
			}
			if name != plain(name) {
				t.Errorf("%s goes by %q, which no heading is once it is made plain", c.Name, name)
			}
			names[name] = c.Name
		}
		fields[c.field] = true
	}
	b := Booking{Priority: "?", Cargo: Cargo{WeightKg: -1, Value: "?", Counted: "?"}, Receiver: Party{Name: "x"}}
	b.Pickup, b.Due = new(now.AddDate(2, 0, 0)), new(now.AddDate(-1, 0, 0))
	_, err := b.Check(now)
	refused, ok := apperror.As(err)
	if !ok {
		t.Fatal(err)
	}
	for field := range refused.Fields {
		if !fields[field] {
			t.Errorf("%s has no column to say what is wrong with it", field)
		}
	}
}

// TestImportTemplate: the file to start from is one that can be sent back.
func TestImportTemplate(t *testing.T) {
	got, err := ReadImport(ImportTemplate(), time.UTC, time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC))
	if err != nil || len(got.Rows) != 1 || got.Bad != 0 || len(got.Ignored) != 0 {
		t.Fatalf("the template: %+v, %v", got, err)
	}
	if d := got.Rows[0].Details; d.Receiver == nil || d.Goods.Unit != "bags" || d.Pickup == nil || d.Instructions == "" {
		t.Errorf("its example: %+v", d)
	}
}
