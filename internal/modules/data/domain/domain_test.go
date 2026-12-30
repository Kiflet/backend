package domain

import (
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestFormer(t *testing.T) {
	if d, s := Former(true), Former(false); d != "Former driver" || s != "Former staff member" {
		t.Errorf("a driver is %q, others are %q", d, s)
	}
}

func TestConfirm(t *testing.T) {
	for typed, ok := range map[string]bool{
		"Abay Freight": true, "  Abay Freight\n": true, "abay freight": false, "Abay": false, "": false,
	} {
		err := Confirm("Abay Freight", typed)
		if (err == nil) != ok {
			t.Errorf("%q: %v", typed, err)
		}
		if refused, is := apperror.As(err); !ok && (!is || refused.Field != "confirm") {
			t.Errorf("%q: %v doesn't name its field", typed, err)
		}
	}
}
