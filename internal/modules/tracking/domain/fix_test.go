package domain

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

var now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

// atAdama is a fix that a phone took there a minute ago.
func atAdama(change func(*Fix)) Fix {
	f := Fix{
		ClientID: "f3b8d1a4-0c55-4c43-8f3c-0d8a3f5b1c11", Lat: 8.54, Lng: 39.27, RecordedAt: now.Add(-time.Minute),
		Accuracy: new(12.5), Speed: new(62.0), Heading: new(90.0), Battery: new(81),
	}
	if change != nil {
		change(&f)
	}
	return f
}

func TestCheckedFixes(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Fix)
		real   bool
	}{
		"a fix":                       {nil, true},
		"as vague as one may be":      {func(f *Fix) { f.Accuracy = new(5000.0) }, true},
		"vaguer":                      {func(f *Fix) { f.Accuracy = new(5000.1) }, false},
		"that says nothing of itself": {func(f *Fix) { f.Accuracy, f.Speed, f.Heading, f.Battery = nil, nil, nil, nil }, true},
		"at sea":                      {func(f *Fix) { f.Lat, f.Lng = 0, 0 }, false},
		"no latitude":                 {func(f *Fix) { f.Lat = math.NaN() }, false},
		"no longitude":                {func(f *Fix) { f.Lng = math.NaN() }, false},
		"a clock a minute fast":       {func(f *Fix) { f.RecordedAt = now.Add(time.Minute) }, true},
		"a clock faster than that":    {func(f *Fix) { f.RecordedAt = now.Add(time.Minute + time.Second) }, false},
		"kept for thirty days":        {func(f *Fix) { f.RecordedAt = now.Add(-30 * 24 * time.Hour) }, true},
		"kept for longer":             {func(f *Fix) { f.RecordedAt = now.Add(-30*24*time.Hour - time.Second) }, false},
	} {
		if _, ok := atAdama(c.change).Checked(now); ok != c.real {
			t.Errorf("%s: real %t, want %t", name, ok, c.real)
		}
	}
}

// A measure that can't be is dropped, and the fix is kept.
func TestMeasuresThatCannotBe(t *testing.T) {
	for name, c := range map[string]struct {
		battery        int
		speed, heading float64
		kept           bool
	}{
		"the least":      {0, 0, 0, true},
		"the most":       {100, 199.9, 359.9, true},
		"less than none": {-1, -0.1, -1, false},
		"too much":       {101, 200, 360, false},
	} {
		f, ok := atAdama(func(f *Fix) { f.Battery, f.Speed, f.Heading = &c.battery, &c.speed, &c.heading }).Checked(now)
		if !ok || (f.Battery != nil) != c.kept || (f.Speed != nil) != c.kept || (f.Heading != nil) != c.kept {
			t.Errorf("%s: %v, %v, %v, real %t", name, f.Battery, f.Speed, f.Heading, ok)
		}
	}
}

// The same fix has the same ID however often it is sent, and another has another.
func TestIDs(t *testing.T) {
	its := func(name string, lat float64) uuid.UUID { return Fix{ClientID: name, Lat: lat, Lng: 39}.ID() }
	if got := its("f3b8d1a4-0c55-4c43-8f3c-0d8a3f5b1c11", 9); got.String() != "f3b8d1a4-0c55-4c43-8f3c-0d8a3f5b1c11" {
		t.Errorf("a phone's own ID became %s", got)
	}
	// Those made for names that aren't IDs never change either: fixes stored under
	// them are sent again after an update of the server.
	if got := its("p1", 9); got.String() != "a96d14a9-d5c1-5f6a-af0f-f1a9c6645ce7" {
		t.Errorf("p1 is %s", got)
	}
	if its("p1", 9) != its("p1", 10) || its("p1", 9) == its("p2", 9) {
		t.Error("a name that isn't an ID doesn't make one of its own")
	}
	if first, again := its("", 9), its("", 9); first != again || first == its("", 10) {
		t.Error("a fix without a name isn't known by its place")
	}
}
