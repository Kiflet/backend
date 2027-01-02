package domain

import (
	"testing"
	"time"
)

func TestCursor(t *testing.T) {
	c := Cursor{Driver: id(7), Seq: 41, Profile: 0xfeedface}
	// Phones hold these for weeks: what one is made of doesn't change with a deploy.
	const held = "AQcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAKQAAAAD-7frO"
	if c.String() != held {
		t.Errorf("a cursor is %q, want %q", c, held)
	}
	if got, ok := ParseCursor(held); !ok || got != c {
		t.Errorf("read back: %+v %v, want %+v", got, ok, c)
	}
	// What a PWA loaded before the feed sends, and anything else, is no cursor: the sync
	// answers it with a full download.
	beyond := Cursor{Driver: id(7), Seq: -1}.String()
	for _, s := range []string{
		"", time.Now().Format(time.RFC3339Nano), "2026-11-20T03:00:00Z", "not a cursor", held[:20], "Ag" + held[2:], beyond,
	} {
		if got, ok := ParseCursor(s); ok {
			t.Errorf("%q read as the cursor %+v", s, got)
		}
	}
}

// The digest is in the cursors that phones hold, so a change to the profile's JSON has
// every phone sent its profile again. That is harmless, but not for no reason.
func TestDigest(t *testing.T) {
	p := Profile{
		ID: "7", Name: "Abebe", Phone: "0911", Company: "Abyssinia", Vehicle: "3-A12345", MustChangePIN: true,
		SMSNumber: "8181", OfficePhone: "0115", Settings: Settings{Language: "am", BatterySaver: true, Vibrate: true},
	}
	got, err := p.Digest()
	if err != nil || got != 0x867cd7075e51a59b {
		t.Errorf("the digest is %#x, %v", got, err)
	}
	p.Vehicle = ""
	if other, _ := p.Digest(); other == got {
		t.Error("a changed profile has the same digest")
	}
}
