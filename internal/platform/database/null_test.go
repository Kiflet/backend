package database

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOrNull(t *testing.T) {
	if got := OrNull(uuid.Nil); got != nil {
		t.Errorf("no ID is stored as %v, want NULL", got)
	}
	if id := uuid.New(); *OrNull(id) != id {
		t.Errorf("%s is stored as %v", id, OrNull(id))
	}
	// No time is no time wherever it was read: a zero time in another zone
	// differs from time.Time{} by ==.
	for _, none := range []time.Time{{}, time.Time{}.In(time.FixedZone("EAT", 3*60*60))} {
		if got := OrNull(none); got != nil {
			t.Errorf("no time is stored as %v, want NULL", got)
		}
	}
	if at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC); !OrNull(at).Equal(at) {
		t.Errorf("%s is stored as %v", at, OrNull(at))
	}
}

func TestOrZero(t *testing.T) {
	if got := OrZero[uuid.UUID](nil); got != uuid.Nil {
		t.Errorf("NULL is read as %s, want no ID", got)
	}
	if id := uuid.New(); OrZero(&id) != id {
		t.Errorf("%s is read as %s", id, OrZero(&id))
	}
}
