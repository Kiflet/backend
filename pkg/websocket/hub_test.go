package websocket

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kiflet/backend/pkg/logger"
)

func newHub() *Hub { return NewHub(time.Now, logger.Discard()) }

// joined is a client that has joined, of a dispatcher.
func joined(h *Hub, company, user string) *Client {
	c := NewClient(h, company, user, "dispatcher")
	h.Join(c)
	return c
}

// sent is what waits to be sent to a client.
func sent(c *Client) (got []string) {
	for {
		select {
		case m := <-c.send:
			got = append(got, string(m))
		default:
			return got
		}
	}
}

func TestJoinAndLeave(t *testing.T) {
	h := newHub()
	if n := h.ClientCount(); n != 0 {
		t.Fatalf("%d clients at first", n)
	}
	first, second, other := joined(h, "a", "1"), joined(h, "a", "2"), joined(h, "b", "3")
	h.Join(first) // again
	if n := h.ClientCount(); n != 3 {
		t.Errorf("%d clients, want 3", n)
	}
	h.Leave(first)
	h.Leave(first) // again
	h.Leave(NewClient(h, "a", "4", "admin"))
	if n := h.ClientCount(); n != 2 {
		t.Errorf("%d clients after one left, want 2", n)
	}
	if _, open := <-first.send; open {
		t.Error("a client that left is still sent to")
	}
	h.send(tenantMessage{"a", []byte("x")})
	if got := sent(second); !slices.Equal(got, []string{"x"}) {
		t.Errorf("the company's other client was sent %q", got)
	}
	h.Leave(second)
	h.Leave(other)
	if len(h.tenants) != 0 {
		t.Errorf("companies without a client are remembered: %v", h.tenants)
	}
}

func TestBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHub()
		go h.Run()
		defer close(h.broadcast)
		mine, colleague, other := joined(h, "a", "1"), joined(h, "a", "2"), joined(h, "b", "3")

		h.BroadcastToTenant("a", []byte("one"))
		h.BroadcastToTenant("a", []byte("two"))
		h.BroadcastToTenant("nobody's", []byte("three"))
		synctest.Wait()

		for _, c := range []*Client{mine, colleague} {
			if got := sent(c); !slices.Equal(got, []string{"one", "two"}) {
				t.Errorf("user %s was sent %q", c.user, got)
			}
		}
		if got := sent(other); got != nil {
			t.Errorf("another company was sent %q", got)
		}
	})
}

// TestSlowClient: one that doesn't keep up misses what comes, and holds nobody up.
func TestSlowClient(t *testing.T) {
	h := newHub()
	slow, quick := joined(h, "a", "1"), joined(h, "a", "2")
	for range clientBuffer {
		h.send(tenantMessage{"a", []byte("before")})
	}
	sent(quick)
	h.send(tenantMessage{"a", []byte("last")})
	if got := sent(quick); !slices.Equal(got, []string{"last"}) {
		t.Errorf("the quick one was sent %q", got)
	}
	if got := sent(slow); len(got) != clientBuffer || slices.Contains(got, "last") {
		t.Errorf("the slow one was sent %d messages, want the first %d", len(got), clientBuffer)
	}
}

// TestRoles: a message that names roles reaches only the clients of those roles
// (audit P1); one that names none reaches everyone in the company.
func TestRoles(t *testing.T) {
	h := newHub()
	admin, dispatcher := NewClient(h, "a", "1", "admin"), joined(h, "a", "2")
	h.Join(admin)
	payment, shipment := `{"type":"payment","roles":["admin","platform_admin"]}`, `{"type":"shipment"}`
	h.send(tenantMessage{"a", []byte(payment)})
	h.send(tenantMessage{"a", []byte(shipment)})
	if got := sent(admin); !slices.Equal(got, []string{payment, shipment}) {
		t.Errorf("the admin was sent %q", got)
	}
	if got := sent(dispatcher); !slices.Equal(got, []string{shipment}) {
		t.Errorf("the dispatcher was sent %q", got)
	}
}

func TestTenants(t *testing.T) {
	h := newHub()
	changed := func(want bool, when string) {
		t.Helper()
		got := false
		select {
		case <-h.Changed():
			got = true
		default:
		}
		if got != want {
			t.Errorf("%s: changed %v, want %v", when, got, want)
		}
	}
	changed(false, "at first")
	first := joined(h, "a", "1")
	changed(true, "a company's first dashboard")
	if got := h.Tenants(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("companies: %q", got)
	}
	second := joined(h, "a", "2")
	h.Leave(first)
	changed(false, "the company still has one open")
	h.Leave(second)
	changed(true, "its last one went")
	if got := h.Tenants(); len(got) != 0 {
		t.Errorf("companies afterwards: %q", got)
	}
}

// TestAwait: a dashboard that opens hears of whatever changes from then on. It waits for
// its company's updates to come here, wherever they come from.
func TestAwait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHub()
		heard := func(company string) bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			return h.Await(ctx, company) == nil
		}
		if !heard("a") {
			t.Error("every company's updates come here, as through Postgres")
		}
		h.Lost()
		if heard("a") {
			t.Error("nobody asked for them")
		}

		opened := make(chan bool, 2)
		for _, company := range []string{"a", "b"} {
			go func() { opened <- heard(company) }()
		}
		synctest.Wait()
		h.Heard("a")
		synctest.Wait()
		if len(opened) != 1 || !<-opened {
			t.Error("not only the company whose updates come was told so")
		}
		if <-opened {
			t.Error("the other's updates never came")
		}

		client := joined(h, "a", "1")
		if h.Drop("a") || !heard("a") {
			t.Error("they stopped with a dashboard open")
		}
		h.Leave(client)
		if !h.Drop("a") || heard("a") {
			t.Error("they went on after the last one went")
		}
		h.Heard("a")
		h.Lost()
		if heard("a") {
			t.Error("the connection was lost")
		}
	})
}
