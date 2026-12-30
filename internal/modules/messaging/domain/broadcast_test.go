package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestBody(t *testing.T) {
	longest := strings.Repeat("ሀ", 500)
	for name, c := range map[string]struct{ written, body, refused string }{
		"as it was written":    {written: "The Adama road is closed.", body: "The Adama road is closed."},
		"with space around it": {written: " \n Wait there. ", body: "Wait there."},
		"as long as it may be": {written: longest, body: longest},
		"nothing":              {refused: "Write a message."},
		"only space":           {written: " \n\t", refused: "Write a message."},
		"too long":             {written: longest + "ሀ", refused: "Keep it under 500 characters: it may go by SMS."},
	} {
		body, err := Body(c.written)
		if c.refused == "" {
			if err != nil || body != c.body {
				t.Errorf("%s: %q, %v", name, body, err)
			}
			continue
		}
		if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Message != c.refused || e.Field != "body" || body != "" {
			t.Errorf("%s: %q, %v; want %q", name, body, err, c.refused)
		}
	}
}

func TestText(t *testing.T) {
	const want = "Abyssinia (Almaz) to all drivers: Wait there."
	if got := Text("Abyssinia", "Almaz", "Wait there."); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestByText(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	phone := new("0911234567")
	for name, c := range map[string]struct {
		driver Recipient
		want   bool
	}{
		"their app is on":         {Recipient{Phone: phone, LastSyncAt: new(now.Add(-15 * time.Minute))}, false},
		"their app is quiet":      {Recipient{Phone: phone, LastSyncAt: new(now.Add(-15*time.Minute - time.Second))}, true},
		"they never used it":      {Recipient{Phone: phone}, true},
		"they have no number":     {Recipient{LastSyncAt: new(now.Add(-time.Hour))}, false},
		"nor ever used their app": {Recipient{}, false},
	} {
		if got := c.driver.ByText(now); got != c.want {
			t.Errorf("%s: by SMS %v, want %v", name, got, c.want)
		}
	}
}
