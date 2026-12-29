package driversync

import "time"

// Connection is how lately a driver's phone was heard from. Its words are
// internal/platform/text's.
type Connection string

// How lately.
const (
	Live    Connection = "live"
	Stale   Connection = "stale"
	Offline Connection = "offline"
	Never   Connection = "never" // the driver hasn't signed in
)

// Connections lists them.
var Connections = []Connection{Live, Stale, Offline, Never}

const (
	liveFor  = 15 * time.Minute
	staleFor = 4 * time.Hour
)

// ConnectionAt is the connection now of a phone last heard from at last; nil is
// one that never was.
func ConnectionAt(last *time.Time, now time.Time) Connection {
	if last == nil || last.IsZero() {
		return Never
	}
	switch age := now.Sub(*last); {
	case age <= liveFor:
		return Live
	case age <= staleFor:
		return Stale
	default:
		return Offline
	}
}
