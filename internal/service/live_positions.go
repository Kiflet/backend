package service

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// livePositionsEvery is how often a company's dashboards are told where its
// trucks are now: often enough to watch one move, and one message however
// many moved. A status change or an alert is told at once.
const livePositionsEvery = 5 * time.Second

// livePositionsMax is the most trucks in one message, which has to fit in a
// Postgres NOTIFY when there is no RabbitMQ.
const livePositionsMax = 20

// LivePosition is a truck in a "locations" update, as the map draws it.
type LivePosition struct {
	DriverID string    `json:"driver_id"`
	Name     string    `json:"name"`
	Lat      float64   `json:"lat"`
	Lng      float64   `json:"lng"`
	At       time.Time `json:"at"`
	SpeedKPH *float64  `json:"speed_kph"`
	Battery  *int      `json:"battery"`
}

// livePositions gathers where trucks have moved to since the last update,
// the newest of each.
type livePositions struct {
	mu    sync.Mutex
	moved map[pgtype.UUID]map[string]LivePosition // by company, then driver
}

func (l *livePositions) add(tenantID pgtype.UUID, p LivePosition) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.moved == nil {
		l.moved = map[pgtype.UUID]map[string]LivePosition{}
	}
	drivers := l.moved[tenantID]
	if drivers == nil {
		drivers = map[string]LivePosition{}
		l.moved[tenantID] = drivers
	}
	if had, ok := drivers[p.DriverID]; !ok || p.At.After(had.At) {
		drivers[p.DriverID] = p
	}
}

func (l *livePositions) take() map[pgtype.UUID]map[string]LivePosition {
	l.mu.Lock()
	defer l.mu.Unlock()
	moved := l.moved
	l.moved = nil
	return moved
}

// RunLive tells the dashboards where trucks have moved to, every few
// seconds until ctx ends. Every process that stores positions runs it.
func (s *TrackingService) RunLive(ctx context.Context) {
	tick := time.NewTicker(livePositionsEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.PublishMoved()
			return
		case <-tick.C:
			s.PublishMoved()
		}
	}
}

// PublishMoved sends each company where its trucks have moved to since the
// last time.
func (s *TrackingService) PublishMoved() {
	for tenantID, drivers := range s.moved.take() {
		batch := make([]LivePosition, 0, min(len(drivers), livePositionsMax))
		send := func() {
			s.publish(tenantID, "locations", map[string]any{"drivers": batch})
			batch = batch[:0]
		}
		for _, p := range drivers {
			if batch = append(batch, p); len(batch) == livePositionsMax {
				send()
			}
		}
		if len(batch) > 0 {
			send()
		}
	}
}
