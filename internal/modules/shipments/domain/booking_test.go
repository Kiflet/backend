package domain

import (
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

var now = time.Date(2026, 12, 29, 9, 30, 0, 0, time.UTC)

// good is a booking with nothing wrong with it, and nothing that may be left out.
func good() Booking {
	return Booking{
		Origin:      Place{Town: "Addis Ababa", Address: "Kality, gate 3"},
		Destination: Place{Town: "nazret"},
		Customer:    Party{Name: " Abyssinia Traders ", Phone: "+251911223344"},
	}
}

func TestCheck(t *testing.T) {
	b := good()
	b.Receiver = Party{Name: "Lakeside Hardware", Phone: "0913220011"}
	b.Cargo = Cargo{Description: "Cement", WeightKg: 10_000, Value: "1,250.50", Pieces: 200, Unit: " bags "}
	b.Instructions = " Call first "
	b.Pickup, b.Due = new(now.Add(time.Hour)), new(now.Add(24*time.Hour))
	got, err := b.Check(now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != PriorityNormal || got.Customer != (Party{"Abyssinia Traders", "0911223344"}) ||
		*got.Receiver != (Party{"Lakeside Hardware", "0913220011"}) || got.Instructions != "Call first" {
		t.Errorf("the details: %+v", got)
	}
	if got.Goods != (Goods{"Cement", 10_000, 125_050, 200, "bags"}) {
		t.Errorf("the goods: %+v", got.Goods)
	}
	if got.Destination.Town != "Adama" || got.Destination.Address != "Adama" || got.Destination.Precise {
		t.Errorf("a town by another of its names, alone: %+v", got.Destination)
	}
	if !got.Pickup.Equal(*b.Pickup) || !got.Due.Equal(*b.Due) {
		t.Errorf("the times: %v and %v", got.Pickup, got.Due)
	}

	if got, err = good().Check(now); err != nil {
		t.Fatal(err)
	}
	if got.Receiver != nil || got.Pickup != nil || got.Due != nil || got.Goods != (Goods{}) {
		t.Errorf("what was left out was made up: %+v", got)
	}
}

// TestCheckNamesEveryField: everything wrong with a booking is said at once, and
// the first of it is what a form shows.
func TestCheckNamesEveryField(t *testing.T) {
	b := good()
	b.Priority, b.Destination.Town, b.Customer = "whenever", "Atlantis", Party{Phone: "12"}
	b.Cargo = Cargo{WeightKg: -1, Value: "-3", Counted: "bales"}
	b.Pickup, b.Due = new(now.AddDate(2, 0, 0)), new(now.AddDate(0, 0, -2))
	_, err := b.Check(now)
	refused, ok := apperror.As(err)
	if !ok {
		t.Fatalf("a bad booking: %v", err)
	}
	want := []string{
		"cargo_pieces", "cargo_value", "cargo_weight", "customer_name", "customer_phone",
		"destination_city", "estimated_delivery", "planned_pickup", "priority",
	}
	if got := slices.Sorted(maps.Keys(refused.Fields)); !slices.Equal(got, want) {
		t.Errorf("it names %v, want %v", got, want)
	}
	if refused.Field != "priority" || refused.Message != refused.Fields["priority"] {
		t.Errorf("first %q: %q", refused.Field, refused.Message)
	}
}

func TestCheckRefuses(t *testing.T) {
	long := strings.Repeat("ሀ", 201)
	for name, c := range map[string]struct {
		change      func(*Booking)
		field, says string
	}{
		"no origin":            {func(b *Booking) { b.Origin.Town = " " }, "origin_city", "Choose a town."},
		"an unknown town":      {func(b *Booking) { b.Origin.Town = "Atlantis" }, "origin_city", `"Atlantis"`},
		"a pin in Spain":       {func(b *Booking) { b.Origin.Pin = &Pin{40, -3} }, "origin_city", "outside the area"},
		"nowhere to go":        {func(b *Booking) { b.Destination = b.Origin }, "destination_city", "same as the origin"},
		"no name":              {func(b *Booking) { b.Customer.Name = "" }, "customer_name", "Enter"},
		"a long name":          {func(b *Booking) { b.Customer.Name = long }, "customer_name", "too long"},
		"a receiver's number":  {func(b *Booking) { b.Receiver.Phone = "0913220011" }, "consignee_name", "clear their phone"},
		"a receiver's name":    {func(b *Booking) { b.Receiver.Name = "Lakeside" }, "consignee_phone", "clear their name"},
		"a receiver's length":  {func(b *Booking) { b.Receiver = Party{long, "0913220011"} }, "consignee_name", "too long"},
		"a receiver's mistake": {func(b *Booking) { b.Receiver = Party{"Lakeside", "12"} }, "consignee_phone", "mobile number"},
		"the customer again":   {func(b *Booking) { b.Receiver = Party{"Me", "0911 22 33 44"} }, "consignee_phone", "customer's number"},
		"too heavy":            {func(b *Booking) { b.Cargo.WeightKg = 200_001 }, "cargo_weight", "200,000"},
		"no number":            {func(b *Booking) { b.Cargo.WeightKg = math.NaN() }, "cargo_weight", "200,000"},
		"half a santim":        {func(b *Booking) { b.Cargo.Value = "12.345" }, "cargo_value", "two decimals"},
		"a trillion birr":      {func(b *Booking) { b.Cargo.Value = "1000000000000" }, "cargo_value", "two decimals"},
		"too many pieces":      {func(b *Booking) { b.Cargo.Pieces = 1_000_001 }, "cargo_pieces", "1,000,000"},
		"fewer than none":      {func(b *Booking) { b.Cargo.Pieces = -1 }, "cargo_pieces", "1,000,000"},
		"a long unit":          {func(b *Booking) { b.Cargo = Cargo{Pieces: 1, Unit: long} }, "cargo_pieces", "30 letters"},
		"bales, not counted":   {func(b *Booking) { b.Cargo.Unit = "bales" }, "cargo_pieces", "how many"},
		"due before pickup": {func(b *Booking) {
			b.Pickup, b.Due = new(now.Add(2*time.Hour)), new(now.Add(time.Hour))
		}, "estimated_delivery", "before the pickup"},
	} {
		t.Run(name, func(t *testing.T) {
			b := good()
			c.change(&b)
			_, err := b.Check(now)
			refused, ok := apperror.As(err)
			if !ok || refused.Field != c.field || !strings.Contains(refused.Message, c.says) {
				t.Errorf("got %+v, want %s to say %q", refused, c.field, c.says)
			}
		})
	}
}

func TestLocate(t *testing.T) {
	for name, c := range map[string]struct {
		place Place
		want  Location
	}{
		"a pin in a town":        {Place{Address: "Merkato", Pin: &Pin{9.0105, 38.7613}}, Location{"Addis Ababa", "Merkato", 9.0105, 38.7613, true}},
		"a pin and its town":     {Place{Town: "nazret", Pin: &Pin{8.55, 39.28}}, Location{"Adama", "Adama", 8.55, 39.28, true}},
		"a pin far from any":     {Place{Address: "Km 200", Pin: &Pin{6.0, 44.5}}, Location{"", "Km 200", 6.0, 44.5, true}},
		"a pin at a place named": {Place{Town: "Our farm", Pin: &Pin{6.0, 44.5}}, Location{"Our farm", "Our farm", 6.0, 44.5, true}},
	} {
		t.Run(name, func(t *testing.T) {
			var bad apperror.Problems
			if got, ok := c.place.locate("origin_city", &bad); !ok || got != c.want || bad.Err() != nil {
				t.Errorf("found %+v (%v), want %+v", got, bad.Err(), c.want)
			}
		})
	}
}

func TestPinAt(t *testing.T) {
	if got := PinAt(new(9.0), new(38.0)); got == nil || *got != (Pin{9, 38}) {
		t.Errorf("a pin: %+v", got)
	}
	for _, half := range [][2]*float64{{nil, nil}, {new(9.0), nil}, {nil, new(38.0)}, {new(0.0), new(0.0)}} {
		if got := PinAt(half[0], half[1]); got != nil {
			t.Errorf("no pin was sent, got %+v", got)
		}
	}
}

// TestKeepDue: a late load can have its other details changed, though the time it
// was due at has passed; another time in the past is still refused.
func TestKeepDue(t *testing.T) {
	was := now.AddDate(0, 0, -3).Add(12 * time.Second)
	b := good()
	b.Due = new(was.Truncate(time.Minute)) // as a form sends it back
	if _, err := b.Check(now); err == nil {
		t.Error("a new load that was due three days ago was taken")
	}
	b.KeepDue(&was)
	if d, err := b.Check(now); err != nil || d.Due == nil {
		t.Errorf("due when it was: %v, %v", d.Due, err)
	}
	b.Due = new(was.Add(time.Hour))
	b.KeepDue(&was)
	if _, err := b.Check(now); err == nil {
		t.Error("it was moved to another time in the past")
	}
	b.Due = nil
	b.KeepDue(&was)
	if d, err := b.Check(now); err != nil || d.Due != nil {
		t.Errorf("a time taken away: %v, %v", d.Due, err)
	}
}

func TestParsePieces(t *testing.T) {
	for typed, want := range map[string]struct {
		pieces int
		unit   string
	}{
		"":             {0, ""},
		"  ":           {0, ""},
		"152 bales":    {152, "bales"},
		"152":          {152, ""},
		"1,200 bags":   {1200, "bags"},
		" 40  pallets": {40, "pallets"},
		"12ctn":        {12, "ctn"},
	} {
		pieces, unit, err := ParsePieces(typed)
		if err != nil || pieces != want.pieces || unit != want.unit {
			t.Errorf("ParsePieces(%q) = %d, %q, %v; want %d, %q", typed, pieces, unit, err, want.pieces, want.unit)
		}
	}
	for _, typed := range []string{"bales", "0 bags", "-3 bags", ",", "x12"} {
		if _, _, err := ParsePieces(typed); err == nil {
			t.Errorf("ParsePieces(%q) was taken", typed)
		}
	}
}

func TestLeaves(t *testing.T) {
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	for name, c := range map[string]struct {
		pickup *time.Time
		want   time.Time
	}{"none agreed": {nil, now}, "to come": {&later, later}, "passed": {&earlier, now}} {
		if got := (Details{Pickup: c.pickup}).Leaves(now); !got.Equal(c.want) {
			t.Errorf("%s: leaves at %v, want %v", name, got, c.want)
		}
	}
}

func TestTrackingNumber(t *testing.T) {
	n := NewTrackingNumber(now)
	code, ok := strings.CutPrefix(n, "ET-20261229-")
	if !ok || len(code) != trackingCode || strings.Trim(code, trackingAlphabet) != "" {
		t.Errorf("a tracking number: %q", n)
	}
	if NewTrackingNumber(now) == n {
		t.Error("two loads have one number")
	}
}
