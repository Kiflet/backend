package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/modules/messaging"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
)

const (
	// pushPrefetch is how many events the consumer of notify.push takes at
	// a time: their pushes go to Expo together.
	pushPrefetch = 100
	// pushTries is how often a push is tried. It is one fewer than the
	// queue would allow, so that none is parked for a person: by then the
	// phone has synced, or its driver has had a text.
	pushTries = 3
)

// teller sends drivers what events mean for them (notify/app.Pushes).
type teller interface {
	Tell(ctx context.Context, events []notify.Event) []error
}

// tellLoop is how drivers' pushes are sent: by the workers, from RabbitMQ's
// queue of events, or without it by the process a change was made in, from
// the bus. Nil when this process sends none.
func tellLoop(cfg *config.Config, b *broker.Broker, bus events.Bus, p teller, log *slog.Logger) loop {
	if b != nil {
		// Even with no one to send them: the queue fills with every event.
		if !cfg.Roles.Has("worker") {
			return nil
		}
		return func(ctx context.Context) { b.Consume(ctx, "notify.push", pushPrefetch, tellDrivers(p, log)) }
	}
	if cfg.Push.Provider == config.None || cfg.Push.Provider == "" {
		return nil
	}
	local := newLocalPushes(p, log)
	bus.After("shipment.*", local.add)
	bus.After(messaging.BroadcastSent, local.add)
	return local.Run
}

// tellDrivers is the consumer of notify.push, which RabbitMQ gives every
// shipment event and broadcast: most mean nothing to a driver.
func tellDrivers(p teller, log *slog.Logger) broker.Handler {
	return func(ctx context.Context, batch []broker.Delivery) error {
		evs := make([]notify.Event, len(batch))
		for i, d := range batch {
			e := d.Envelope
			evs[i] = notify.Event{Type: e.Type, TenantID: e.TenantID, OccurredAt: e.OccurredAt, Payload: e.Payload}
		}
		errs := broker.Errors(p.Tell(ctx, evs))
		for i, err := range errs {
			if err != nil && batch[i].Attempt >= pushTries && ctx.Err() == nil {
				log.WarnContext(ctx, "gave up on a push", logger.Err(err), slog.String("type", evs[i].Type))
				errs[i] = nil
			}
		}
		return errs.Err()
	}
}

// localPushes tells drivers without RabbitMQ: the process a change was made
// in sends its pushes, once the change is committed. Those waiting when it
// stops are lost, and the phones sync as they would have.
type localPushes struct {
	pushes  teller
	log     *slog.Logger
	waiting chan notify.Event
	retry   time.Duration
}

func newLocalPushes(p teller, log *slog.Logger) *localPushes {
	return &localPushes{pushes: p, log: log, waiting: make(chan notify.Event, 1000), retry: 5 * time.Second}
}

// add takes an event from the bus, without making its request wait.
func (l *localPushes) add(ctx context.Context, e events.Event) {
	raw, err := json.Marshal(e.Payload)
	if err != nil {
		l.log.ErrorContext(ctx, "an event for the pushes", logger.Err(err), slog.String("type", e.Type))
		return
	}
	select {
	case l.waiting <- notify.Event{Type: e.Type, TenantID: e.TenantID.String(), OccurredAt: time.Now(), Payload: raw}:
	default:
		l.log.WarnContext(ctx, "too many pushes waiting; one is left out", slog.String("type", e.Type))
	}
}

// Run sends what is added until ctx ends.
func (l *localPushes) Run(ctx context.Context) {
	for {
		var batch []notify.Event
		select {
		case <-ctx.Done():
			return
		case e := <-l.waiting:
			batch = append(batch, e)
		}
		for more := true; more && len(batch) < pushPrefetch; {
			select {
			case e := <-l.waiting:
				batch = append(batch, e)
			default:
				more = false
			}
		}
		for try := 1; len(batch) > 0; try++ {
			var failed []notify.Event
			for i, err := range l.pushes.Tell(ctx, batch) {
				if err == nil {
					continue
				}
				if try >= pushTries {
					l.log.WarnContext(ctx, "gave up on a push", logger.Err(err), slog.String("type", batch[i].Type))
					continue
				}
				failed = append(failed, batch[i])
			}
			if batch = failed; len(batch) == 0 {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(l.retry):
			}
		}
	}
}
