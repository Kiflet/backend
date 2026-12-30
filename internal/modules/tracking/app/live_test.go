package app

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

func TestPublish(t *testing.T) {
	p := nothing()
	l := p.live()
	small, large, driver := uuid.New(), uuid.New(), uuid.New()
	l.Publish(t.Context())
	if len(p.told) != 0 {
		t.Fatal("an update though nothing moved")
	}
	// Two workers' positions, the older one last.
	l.moved(small, Truck{DriverID: driver, Lat: 9.2, At: now})
	l.moved(small, Truck{DriverID: driver, Lat: 9.1, At: now.Add(-time.Minute)})
	for i := range 45 {
		l.moved(large, Truck{
			DriverID: uuid.New(), Name: fmt.Sprint("ሀና ግርማ ወልደ ሚካኤል", i), Lat: 9.123456, Lng: 38.123456, At: now,
			SpeedKPH: new(61.23), Battery: new(100),
		})
	}
	l.Publish(t.Context())
	l.Publish(t.Context()) // nothing more to say

	count := func(company uuid.UUID) (trucks int) {
		for _, m := range p.told[company] {
			// In a Postgres NOTIFY, when there is no RabbitMQ (internal/app's maxNotify).
			if m.Type != "locations" || m.size > 7000 {
				t.Errorf("a message of type %q and %d bytes", m.Type, m.size)
			}
			trucks += len(m.Data.Drivers)
		}
		return trucks
	}
	if n := count(small); n != 1 || len(p.told[small]) != 1 || p.told[small][0].Data.Drivers[0].Lat != 9.2 {
		t.Errorf("the small company was told %+v, want its newest position once", p.told[small])
	}
	if n := count(large); n != 45 || len(p.told[large]) != 3 {
		t.Errorf("the large company: %d messages, %d trucks; want 3 and 45", len(p.told[large]), n)
	}
}

// The dashboards are told every five seconds, and of what is left when the app stops.
func TestRunLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := nothing()
		l := p.live()
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { l.Run(ctx); close(done) }()

		l.moved(company, Truck{DriverID: uuid.New(), At: now})
		time.Sleep(liveEvery - time.Millisecond)
		synctest.Wait()
		if len(p.told[company]) != 0 {
			t.Error("told before five seconds were over")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(p.told[company]) != 1 {
			t.Errorf("told %d times after five seconds", len(p.told[company]))
		}
		l.moved(company, Truck{DriverID: uuid.New(), At: now})
		stop()
		<-done
		if len(p.told[company]) != 2 {
			t.Errorf("told %d times once it stopped", len(p.told[company]))
		}
	})
}
