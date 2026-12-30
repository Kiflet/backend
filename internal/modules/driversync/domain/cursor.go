package domain

import (
	"encoding/base64"
	"encoding/binary"

	"github.com/google/uuid"
)

// Cursor is where a phone's copy stands: the last entry of its driver's feed that it has
// seen, and the digest of the profile it was last sent, so that the profile is sent again
// only when it changed. The phone holds it as an opaque string, and sends it back as
// since.
type Cursor struct {
	Driver  uuid.UUID
	Seq     int64
	Profile uint64
}

const (
	// cursorVersion is the first byte of a cursor.
	cursorVersion = 1
	// cursorLength is a cursor's: its version, the driver, the number and the digest.
	cursorLength = 1 + 16 + 8 + 8
)

// String is the cursor as the phone holds it.
func (c Cursor) String() string {
	b := make([]byte, 0, cursorLength)
	b = append(b, cursorVersion)
	b = append(b, c.Driver[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(c.Seq)) // a feed's number, never negative
	b = binary.BigEndian.AppendUint64(b, c.Profile)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseCursor reads a cursor; false for anything else, such as the timestamps that a PWA
// loaded before the feed sends.
func ParseCursor(s string) (Cursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) != cursorLength || b[0] != cursorVersion {
		return Cursor{}, false
	}
	c := Cursor{
		Driver:  uuid.UUID(b[1:17]),
		Seq:     int64(binary.BigEndian.Uint64(b[17:25])), // checked against the head before use
		Profile: binary.BigEndian.Uint64(b[25:]),
	}
	return c, c.Seq >= 0
}
