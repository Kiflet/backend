package websocket

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kiflet/backend/pkg/logger"
)

func newTestHubLogger() *slog.Logger {
	return logger.Discard()
}

func newTestHubClient(t *testing.T, hub *Hub, tenantID, userID string) *Client {
	return NewClient(hub, tenantID, userID, "dispatcher")
}

func TestNewHub(t *testing.T) {
	hub := NewHub(newTestHubLogger())

	require.NotNil(t, hub)
	assert.NotNil(t, hub.Unregister)
	assert.Equal(t, 0, hub.ClientCount())
}

func TestHub_registerClient(t *testing.T) {
	t.Run("adds the client to its company", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")

		hub.Join(client)

		assert.True(t, hub.tenants["tenant-123"][client])
		assert.Equal(t, 1, hub.ClientCount())
	})

	t.Run("keeps a company's clients together", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client1 := newTestHubClient(t, hub, "tenant-123", "user-1")
		client2 := newTestHubClient(t, hub, "tenant-123", "user-2")

		hub.Join(client1)
		hub.Join(client2)

		assert.Equal(t, 2, hub.ClientCount())
		assert.Len(t, hub.tenants, 1)
		assert.Len(t, hub.tenants["tenant-123"], 2)
	})

	t.Run("keeps companies apart", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client1 := newTestHubClient(t, hub, "tenant-123", "user-1")
		client2 := newTestHubClient(t, hub, "tenant-456", "user-2")

		hub.Join(client1)
		hub.Join(client2)

		assert.Equal(t, 2, hub.ClientCount())
		assert.Len(t, hub.tenants["tenant-123"], 1)
		assert.Len(t, hub.tenants["tenant-456"], 1)
	})

	t.Run("counts a client registered twice once", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")

		hub.Join(client)
		hub.Join(client)

		assert.Equal(t, 1, hub.ClientCount())
	})
}

func TestHub_unregisterClient(t *testing.T) {
	t.Run("removes the client and closes its channel", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")
		hub.Join(client)
		require.Equal(t, 1, hub.ClientCount())

		hub.unregisterClient(client)

		assert.Equal(t, 0, hub.ClientCount())
		_, open := <-client.Send
		assert.False(t, open, "the client's channel should be closed")
		assert.Empty(t, hub.tenants, "a company with no clients should be forgotten")
	})

	t.Run("ignores a client it doesn't know", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")

		assert.NotPanics(t, func() {
			hub.unregisterClient(client)
		})
	})

	t.Run("ignores a client unregistered twice", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")
		hub.Join(client)

		assert.NotPanics(t, func() {
			hub.unregisterClient(client)
			hub.unregisterClient(client)
		})
	})

	t.Run("keeps the company's other clients", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client1 := newTestHubClient(t, hub, "tenant-123", "user-1")
		client2 := newTestHubClient(t, hub, "tenant-123", "user-2")

		hub.Join(client1)
		hub.Join(client2)
		require.Equal(t, 2, hub.ClientCount())

		hub.unregisterClient(client1)

		assert.Equal(t, 1, hub.ClientCount())
		assert.True(t, hub.tenants["tenant-123"][client2])
	})
}

func TestHub_BroadcastToTenant(t *testing.T) {
	t.Run("reaches the company's clients and nobody else's", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		go hub.Run()
		client1 := newTestHubClient(t, hub, "tenant-123", "user-1")
		client2 := newTestHubClient(t, hub, "tenant-123", "user-2")
		other := newTestHubClient(t, hub, "tenant-456", "user-3")
		hub.Join(client1)
		hub.Join(client2)
		hub.Join(other)

		message := []byte(`{"type":"test"}`)
		hub.BroadcastToTenant("tenant-123", message)

		for _, client := range []*Client{client1, client2} {
			select {
			case msg := <-client.Send:
				assert.Equal(t, message, msg)
			case <-time.After(2 * time.Second):
				t.Fatal("a client of the company did not receive the message")
			}
		}
		select {
		case <-other.Send:
			t.Fatal("another company's client received the message")
		case <-time.After(100 * time.Millisecond):
		}
	})

	t.Run("does nothing for a company with no clients", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		client := newTestHubClient(t, hub, "tenant-123", "user-1")
		hub.Join(client)

		hub.send(tenantMessage{tenantID: "tenant-456", message: []byte("x")})

		assert.Empty(t, client.Send)
	})

	t.Run("skips a client whose buffer is full", func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		slow := newTestHubClient(t, hub, "tenant-123", "user-1")
		quick := newTestHubClient(t, hub, "tenant-123", "user-2")
		hub.Join(slow)
		hub.Join(quick)
		for len(slow.Send) < cap(slow.Send) {
			slow.Send <- []byte("earlier")
		}

		message := []byte(`{"type":"test"}`)
		hub.send(tenantMessage{tenantID: "tenant-123", message: message})

		assert.Len(t, slow.Send, cap(slow.Send))
		assert.Equal(t, message, <-quick.Send)
	})
}

// A message that names roles reaches only the clients of those roles
// (audit P1); one that names none reaches everyone in the company.
func TestHub_Roles(t *testing.T) {
	hub := NewHub(newTestHubLogger())
	admin := NewClient(hub, "tenant-123", "user-1", "admin")
	dispatcher := NewClient(hub, "tenant-123", "user-2", "dispatcher")
	hub.Join(admin)
	hub.Join(dispatcher)

	payment := []byte(`{"type":"payment","data":{},"roles":["admin","platform_admin"]}`)
	hub.send(tenantMessage{tenantID: "tenant-123", message: payment})
	assert.Equal(t, payment, <-admin.Send)
	assert.Empty(t, dispatcher.Send, "a dispatcher was sent a payment")

	shipment := []byte(`{"type":"shipment","data":{}}`)
	hub.send(tenantMessage{tenantID: "tenant-123", message: shipment})
	assert.Equal(t, shipment, <-admin.Send)
	assert.Equal(t, shipment, <-dispatcher.Send)
}

func TestHub_ClientCount(t *testing.T) {
	hub := NewHub(newTestHubLogger())
	assert.Equal(t, 0, hub.ClientCount())

	client1 := newTestHubClient(t, hub, "tenant-123", "user-1")
	hub.Join(client1)
	assert.Equal(t, 1, hub.ClientCount())

	client2 := newTestHubClient(t, hub, "tenant-456", "user-2")
	hub.Join(client2)
	assert.Equal(t, 2, hub.ClientCount())

	hub.unregisterClient(client1)
	assert.Equal(t, 1, hub.ClientCount())
}

func TestHubTenants(t *testing.T) {
	hub := NewHub(newTestHubLogger())
	changed := func() bool {
		select {
		case <-hub.Changed():
			return true
		default:
			return false
		}
	}
	first := newTestHubClient(t, hub, "tenant-1", "user-1")
	second := newTestHubClient(t, hub, "tenant-1", "user-2")
	assert.False(t, changed())

	hub.Join(first)
	assert.True(t, changed(), "a company's first dashboard")
	assert.Equal(t, []string{"tenant-1"}, hub.Tenants())
	hub.Join(second)
	hub.unregisterClient(first)
	assert.False(t, changed(), "the company still has one open")
	hub.unregisterClient(second)
	assert.True(t, changed(), "its last one went")
	assert.Empty(t, hub.Tenants())
}

// A dashboard that opens hears of whatever changes from then on: it waits for its
// company's updates to come here, wherever they come from.
func TestHubAwait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := NewHub(newTestHubLogger())
		waits := func(company string) bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			return hub.Await(ctx, company) != nil
		}
		assert.False(t, waits("tenant-1"), "every company's updates come here, as through Postgres")

		hub.Lost()
		assert.True(t, waits("tenant-1"), "nobody asked for them")

		opened := make(chan bool, 2)
		for _, company := range []string{"tenant-1", "tenant-2"} {
			go func() { opened <- waits(company) }()
		}
		synctest.Wait()
		hub.Heard("tenant-1")
		synctest.Wait()
		assert.Len(t, opened, 1, "only the company whose updates come")
		assert.False(t, <-opened)
		assert.True(t, <-opened, "the other gives up after a while")

		client := newTestHubClient(t, hub, "tenant-1", "user-1")
		hub.Join(client)
		assert.False(t, hub.Drop("tenant-1"), "it has a dashboard open")
		assert.False(t, waits("tenant-1"))
		hub.unregisterClient(client)
		assert.True(t, hub.Drop("tenant-1"), "its last one went")
		assert.True(t, waits("tenant-1"), "its updates were stopped")

		hub.Heard("tenant-1")
		hub.Lost()
		assert.True(t, waits("tenant-1"), "the connection was lost")
	})
}

// What comes while a client's connection opens is sent once it has.
func TestJoinBeforeTheConnection(t *testing.T) {
	hub := NewHub(newTestHubLogger())
	client := newTestHubClient(t, hub, "tenant-1", "user-1")
	hub.Join(client)
	hub.send(tenantMessage{tenantID: "tenant-1", message: []byte(`{"type":"shipment"}`)})
	select {
	case got := <-client.Send:
		assert.JSONEq(t, `{"type":"shipment"}`, string(got))
	default:
		t.Error("an update sent after it joined is lost")
	}
}
