package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
)

// brokenPushes fails each event as many times as its type says.
type brokenPushes struct {
	notify.Pushes
	mu    sync.Mutex
	fails map[string]int
	told  map[string]int
	tried map[string]int
}

func (b *brokenPushes) Tell(_ context.Context, evs []notify.Event) []error {
	b.mu.Lock()
	defer b.mu.Unlock()
	errs := make([]error, len(evs))
	for i, e := range evs {
		b.tried[e.Type]++
		if b.fails[e.Type] > 0 {
			b.fails[e.Type]--
			errs[i] = errors.New("expo is away")
			continue
		}
		b.told[e.Type]++
	}
	return errs
}

func broken(fails map[string]int) *brokenPushes {
	return &brokenPushes{fails: fails, told: map[string]int{}, tried: map[string]int{}}
}

// TestTellDrivers: a push that fails is tried again on its own, and given
// up on rather than parked.
func TestTellDrivers(t *testing.T) {
	p := broken(map[string]int{"shipment.b": 9})
	tell := tellDrivers(p, logger.Discard())
	batch := func(attempt int) []broker.Delivery {
		return []broker.Delivery{{Envelope: broker.Envelope{Type: "shipment.a"}, Attempt: attempt}, {Envelope: broker.Envelope{Type: "shipment.b"}, Attempt: attempt}}
	}
	var each broker.Errors
	if err := tell(context.Background(), batch(1)); !errors.As(err, &each) || each[0] != nil || each[1] == nil {
		t.Errorf("the first time: %v; want only the second to be tried again", err)
	}
	if err := tell(context.Background(), batch(pushTries)); err != nil {
		t.Errorf("the last time: %v; want it given up", err)
	}
}

// TestLocalPushes: without RabbitMQ, the process sends what its own changes
// mean, trying again what fails.
func TestLocalPushes(t *testing.T) {
	p := broken(map[string]int{"shipment.once": 1, "shipment.always": 99})
	l := newLocalPushes(p, logger.Discard())
	l.retry = time.Millisecond
	for _, typ := range []string{"shipment.fine", "shipment.once", "shipment.always"} {
		l.add(context.Background(), events.Event{Type: typ, Payload: map[string]string{}})
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		ok := p.told["shipment.fine"] == 1 && p.told["shipment.once"] == 1 && p.tried["shipment.always"] == pushTries
		p.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("told %v, tried %v", p.told, p.tried)
		}
		time.Sleep(time.Millisecond)
	}
}
