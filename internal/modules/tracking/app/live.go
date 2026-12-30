package app

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/live"
)

const (
	// liveEvery is how often a company's dashboards are told where its trucks are:
	// often enough to watch one move, and one message however many moved.
	liveEvery = 5 * time.Second
	// liveMost is the most trucks in one message, which has to fit in a Postgres NOTIFY
	// when there is no RabbitMQ.
	liveMost = 20
)

// updates tell a company's dashboards that something changed (live.Updates).
type updates interface {
	Send(ctx context.Context, company uuid.UUID, update live.Update)
}

// Truck is a truck in a "locations" update (api/asyncapi/live.yaml), as the map draws
// it.
type Truck struct {
	DriverID uuid.UUID `json:"driver_id"`
	Name     string    `json:"name"`
	Lat      float64   `json:"lat"`
	Lng      float64   `json:"lng"`
	At       time.Time `json:"at"`
	SpeedKPH *float64  `json:"speed_kph"`
	Battery  *int      `json:"battery"`
}

// Live tells the dashboards where trucks have moved to (FR-027).
type Live struct {
	updates updates

	mu sync.Mutex
	// waiting are the trucks that moved since the last update, each where it was seen
	// last, by company and then by driver.
	waiting map[uuid.UUID]map[uuid.UUID]Truck
}

// NewLive makes Live.
func NewLive(u updates) *Live {
	return &Live{updates: u, waiting: map[uuid.UUID]map[uuid.UUID]Truck{}}
}

// moved has a company's dashboards told of a truck with the next update.
func (l *Live) moved(company uuid.UUID, t Truck) {
	l.mu.Lock()
	defer l.mu.Unlock()
	its := l.waiting[company]
	if its == nil {
		its = map[uuid.UUID]Truck{}
		l.waiting[company] = its
	}
	// Two workers may have positions of one driver, the older one last.
	if had, ok := its[t.DriverID]; !ok || t.At.After(had.At) {
		its[t.DriverID] = t
	}
}

// Run tells the dashboards every few seconds until ctx ends. Every process that stores
// positions runs it.
func (l *Live) Run(ctx context.Context) {
	tick := time.NewTicker(liveEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			l.Publish(ctx)
			return
		case <-tick.C:
			l.Publish(ctx)
		}
	}
}

// Publish sends each company where its trucks have moved to since the last time.
func (l *Live) Publish(ctx context.Context) {
	l.mu.Lock()
	waiting := l.waiting
	l.waiting = map[uuid.UUID]map[uuid.UUID]Truck{}
	l.mu.Unlock()
	for company, its := range waiting {
		batch := make([]Truck, 0, min(len(its), liveMost))
		for _, t := range its {
			if batch = append(batch, t); len(batch) == liveMost {
				l.send(ctx, company, batch)
				batch = batch[:0]
			}
		}
		if len(batch) > 0 {
			l.send(ctx, company, batch)
		}
	}
}

// trucks is what a "locations" update carries.
type trucks struct {
	Drivers []Truck `json:"drivers"`
}

func (l *Live) send(ctx context.Context, company uuid.UUID, batch []Truck) {
	l.updates.Send(ctx, company, live.Update{Kind: live.Locations, Data: trucks{Drivers: batch}})
}
