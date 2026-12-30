package domain

import (
	"slices"
	"time"

	"github.com/kiflet/backend/internal/platform/geo"
)

// stopRadius is how far a truck may be from where it stopped and still be standing
// there, in metres: a yard's length, and a phone's error.
const stopRadius = 300

// Standing is where a truck stands and since when, which the check for long stops
// reads.
type Standing struct {
	Lat, Lng float64
	// Since is zero for a truck that has never been seen.
	Since time.Time
	// Counted is when the newest fix counted was recorded.
	Counted time.Time
}

// Follow counts the fixes newer than those counted before, whichever order they come
// in, and returns the newest: nil when all of them are older.
func (s *Standing) Follow(fixes []Fix) *Fix {
	fixes = slices.SortedStableFunc(slices.Values(fixes), func(a, b Fix) int {
		return a.RecordedAt.Compare(b.RecordedAt)
	})
	var newest *Fix
	for i, f := range fixes {
		if !f.RecordedAt.After(s.Counted) {
			continue
		}
		if s.Since.IsZero() || geo.DistanceMeters(s.Lat, s.Lng, f.Lat, f.Lng) > stopRadius {
			s.Lat, s.Lng, s.Since = f.Lat, f.Lng, f.RecordedAt
		}
		s.Counted, newest = f.RecordedAt, &fixes[i]
	}
	return newest
}
