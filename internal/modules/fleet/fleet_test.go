package fleet

import "testing"

func TestOnTimeRate(t *testing.T) {
	if got := (Work{Delivered: 3}).OnTimeRate(); got != nil {
		t.Errorf("nothing was due at a time: %v", *got)
	}
	if got := (Work{WithDueTime: 4, OnTime: 3}).OnTimeRate(); got == nil || *got != 0.75 {
		t.Errorf("three of four: %v", got)
	}
}
