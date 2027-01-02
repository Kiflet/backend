package domain

import "testing"

func TestLittleRoom(t *testing.T) {
	const gibibyte = 1 << 30
	for _, tt := range []struct {
		name        string
		free, total uint64
		want        bool
	}{
		{"half of it left", 50 * gibibyte, 100 * gibibyte, false},
		{"a tenth of it", 10 * gibibyte, 100 * gibibyte, false},
		{"less than a tenth", 10*gibibyte - 1, 100 * gibibyte, true},
		{"a small disk with a gibibyte left", gibibyte, 5 * gibibyte, false},
		{"a small disk with less", gibibyte - 1, 5 * gibibyte, true},
	} {
		if got := LittleRoom(tt.free, tt.total); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}
