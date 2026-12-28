package api

import (
	"encoding/json"
	"testing"
)

// TestOptional: a partial update tells a field left out from null and from a
// value.
func TestOptional(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		set, value bool
		// after is what a record at 5,000 kg holds once the change is made.
		after float64
	}{
		{"left out", `{}`, false, false, 5000},
		{"null", `{"capacity_kg":null}`, true, false, 0},
		{"a value", `{"capacity_kg":7500}`, true, true, 7500},
		{"null, with spaces", `{"capacity_kg" : null }`, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var in VehicleChange
			if err := json.Unmarshal([]byte(tc.body), &in); err != nil {
				t.Fatal(err)
			}
			if in.CapacityKg.Set != tc.set || (in.CapacityKg.Value != nil) != tc.value {
				t.Errorf("read as %+v", in.CapacityKg)
			}
			capacity := 5000.0
			in.CapacityKg.Apply(&capacity)
			if capacity != tc.after {
				t.Errorf("the record holds %v after it, want %v", capacity, tc.after)
			}
		})
	}
	if err := json.Unmarshal([]byte(`{"capacity_kg":"heavy"}`), new(VehicleChange)); err == nil {
		t.Error("a word was read as a weight")
	}
	kg := 12.5
	if b, err := json.Marshal([]Optional[float64]{{Set: true, Value: &kg}, {Set: true}}); err != nil ||
		string(b) != "[12.5,null]" {
		t.Errorf("written as %s, %v", b, err)
	}
}
