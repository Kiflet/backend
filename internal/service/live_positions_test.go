package service

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

type sentUpdates struct {
	mu   sync.Mutex
	sent map[string][][]byte
}

func (s *sentUpdates) BroadcastToTenant(tenantID string, message []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent[tenantID] = append(s.sent[tenantID], message)
}

func TestPublishMoved(t *testing.T) {
	pub := &sentUpdates{sent: map[string][][]byte{}}
	tr := &TrackingService{core: &core{pub: pub}}
	small, large := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	tr.PublishMoved()
	if len(pub.sent) != 0 {
		t.Fatal("an update though nothing moved")
	}
	// Two workers' positions, the older one last.
	tr.moved.add(small, LivePosition{DriverID: "a", Lat: 9.2, At: now})
	tr.moved.add(small, LivePosition{DriverID: "a", Lat: 9.1, At: now.Add(-time.Minute)})
	for i := range 45 {
		tr.moved.add(large, LivePosition{DriverID: fmt.Sprint(i), Name: "ሀና ግርማ ወልደ ሚካኤል", Lat: 9, Lng: 38.123456, At: now})
	}
	tr.PublishMoved()
	tr.PublishMoved() // nothing more to say

	trucks := func(tenant pgtype.UUID) (messages, drivers int, last LivePosition) {
		for _, raw := range pub.sent[tenant.String()] {
			var m struct {
				Type string
				Data struct{ Drivers []LivePosition }
			}
			if err := json.Unmarshal(raw, &m); err != nil || m.Type != "locations" {
				t.Fatalf("%s: %v", raw, err)
			}
			if len(raw) > 7000 {
				t.Errorf("a message of %d bytes doesn't fit in a NOTIFY", len(raw))
			}
			drivers += len(m.Data.Drivers)
			last = m.Data.Drivers[len(m.Data.Drivers)-1]
		}
		return len(pub.sent[tenant.String()]), drivers, last
	}
	if m, d, last := trucks(small); m != 1 || d != 1 || last.Lat != 9.2 {
		t.Errorf("the small company: %d messages, %d trucks, the last at %v; want its newest position once", m, d, last.Lat)
	}
	if m, d, _ := trucks(large); m != 3 || d != 45 {
		t.Errorf("the large company: %d messages, %d trucks; want 3 and 45", m, d)
	}
}
