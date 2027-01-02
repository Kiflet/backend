package http

import (
	"testing"

	"github.com/google/uuid"
)

func TestNewest(t *testing.T) {
	p := &played{fails: map[string]error{}}
	h := New(p, p)
	got, open, err := h.Newest(t.Context(), almaz.TenantID, 4)
	if err != nil || open != 9 || len(got) != 1 || got[0].Message != "Of the newest 4" || got[0].Type.Label == "" {
		t.Errorf("the newest: %+v of %d, %v", got, open, err)
	}
	if got, _, err := h.Newest(t.Context(), uuid.New(), 4); err == nil || got != nil {
		t.Errorf("another company's: %+v, %v", got, err)
	}
}
