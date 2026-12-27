package broker

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// With RabbitMQ gone, and its machine not even refusing, nobody waits longer
// than their patience for a reconnection, however many ask, and those who come
// later don't wait at all.
func TestChannelDoesNotWait(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	var taken []net.Conn // taken and never answered
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			taken = append(taken, c)
			mu.Unlock()
		}
	}()
	b := &Broker{urls: addresses("amqp://" + l.Addr().String()), log: zerolog.Nop()}

	var callers sync.WaitGroup
	for range 20 {
		callers.Go(func() {
			from := time.Now()
			if _, err := b.channel(); err == nil || !strings.Contains(err.Error(), "being made again") {
				t.Errorf("a channel from nowhere: %v", err)
			}
			if took := time.Since(from); took > patience+200*time.Millisecond {
				t.Errorf("waited %s", took)
			}
		})
	}
	callers.Wait()
	from := time.Now()
	_, err = b.channel()
	if took := time.Since(from); err == nil || took > 100*time.Millisecond {
		t.Errorf("a later caller waited %s (%v)", took, err)
	}
	mu.Lock()
	if len(taken) != 1 {
		t.Errorf("%d reconnections at once, want 1", len(taken))
	}
	// The machine refuses now: the next is told so, and why.
	for _, c := range taken {
		c.Close()
	}
	mu.Unlock()
	l.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err = b.channel(); err != nil && strings.Contains(err.Error(), "refused") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a refused connection: %v", err)
		}
	}
	b.Close()
	if _, err := b.channel(); err != errClosed { //nolint:errorlint // returned as it is
		t.Errorf("closed: %v", err)
	}
}
