package websocket

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/kiflet/backend/pkg/metrics"
)

// Hub sends each company's live updates to that company's open dashboards,
// and to nobody else's.
type Hub struct {
	now       func() time.Time
	log       *slog.Logger
	broadcast chan tenantMessage
	changed   chan struct{}

	mutex   sync.RWMutex
	tenants map[string]map[*Client]bool // each company's clients, by tenant ID
	// heard are the companies whose updates come here, nil while every company's do.
	heard map[string]bool
	// hears is closed, and made anew, each time there is another of them.
	hears chan struct{}
}

// hubBuffer is how many messages wait to be handed to the clients.
const hubBuffer = 512

// tenantMessage is a message for a company's dashboards.
type tenantMessage struct {
	tenantID string
	message  []byte
}

// NewHub makes a hub with no dashboard open. Run has it send.
func NewHub(now func() time.Time, log *slog.Logger) *Hub {
	return &Hub{
		now:       now,
		log:       log,
		broadcast: make(chan tenantMessage, hubBuffer),
		changed:   make(chan struct{}, 1),
		tenants:   make(map[string]map[*Client]bool),
		hears:     make(chan struct{}),
	}
}

// Run sends what BroadcastToTenant is given, for as long as the program runs.
func (h *Hub) Run() {
	for msg := range h.broadcast {
		h.send(msg)
	}
}

// Join has a client sent its company's updates from now on. What comes before its
// connection is open waits for it.
func (h *Hub) Join(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.tenants[client.company]
	if clients == nil {
		clients = make(map[*Client]bool)
		h.tenants[client.company] = clients
		h.signal()
	}
	if clients[client] {
		return
	}
	clients[client] = true
	metrics.WebSocketConnections.Inc()

	h.log.Info("WebSocket client connected",
		slog.String("user_id", client.user), slog.String("tenant_id", client.company))
}

// Leave ends what Join began. A client that has left already may leave again.
func (h *Hub) Leave(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.tenants[client.company]
	if !clients[client] {
		return
	}
	delete(clients, client)
	if len(clients) == 0 {
		delete(h.tenants, client.company)
		h.signal()
	}
	close(client.send)
	metrics.WebSocketConnections.Dec()

	h.log.Info("WebSocket client disconnected",
		slog.String("user_id", client.user), slog.String("tenant_id", client.company))
}

// signal says that the companies connected have changed; one is enough
// however many did.
func (h *Hub) signal() {
	select {
	case h.changed <- struct{}{}:
	default:
	}
}

// Lost says that no company's updates come here until Heard says so, one company at a
// time: through RabbitMQ an instance asks for those of the companies it needs. A hub
// that was never told so counts on hearing everything, as through Postgres.
func (h *Hub) Lost() {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	h.heard = map[string]bool{}
}

// Heard says that a company's updates come here from now on.
func (h *Hub) Heard(tenantID string) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	if h.heard == nil || h.heard[tenantID] {
		return
	}
	h.heard[tenantID] = true
	close(h.hears)
	h.hears = make(chan struct{})
}

// Drop asks whether a company's updates may stop coming here: not while it has a
// dashboard open. After a yes the next dashboard waits for Heard again.
func (h *Hub) Drop(tenantID string) bool {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	if len(h.tenants[tenantID]) > 0 {
		return false
	}
	delete(h.heard, tenantID)
	return true
}

// Await waits until a company's updates come here, or ctx ends. A client joins first:
// that is what has them asked for.
func (h *Hub) Await(ctx context.Context, tenantID string) error {
	for {
		h.mutex.RLock()
		heard, more := h.heard == nil || h.heard[tenantID], h.hears
		h.mutex.RUnlock()
		if heard {
			return nil
		}
		select {
		case <-more:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Changed receives when a company's first dashboard connects or its last
// one goes, for whoever brings the hub its messages to ask Tenants again.
func (h *Hub) Changed() <-chan struct{} { return h.changed }

// Tenants are the companies with a dashboard open here.
func (h *Hub) Tenants() []string {
	h.mutex.RLock()
	defer h.mutex.RUnlock()
	return slices.Collect(maps.Keys(h.tenants))
}

// send hands a message to every client of one company that may receive
// it. A client whose buffer is full misses the message: the hub never waits
// for a slow browser.
func (h *Hub) send(msg tenantMessage) {
	h.mutex.RLock()
	defer h.mutex.RUnlock()

	clients := h.tenants[msg.tenantID]
	if len(clients) == 0 {
		return
	}
	roles := rolesOf(msg.message)
	for client := range clients {
		if roles != nil && !slices.Contains(roles, client.role) {
			continue
		}
		select {
		case client.send <- msg.message:
		default:
			h.log.Warn("Client send buffer full, skipping message", slog.String("user_id", client.user))
		}
	}
}

// rolesOf reads the roles a message names, {"roles": [...]}, the only ones
// that may receive it (audit P1): a payment is the admins'. A message that
// names none is for everyone in the company. The roles travel in the
// message, so they cross instances whichever way it does.
func rolesOf(message []byte) []string {
	var m struct {
		Roles []string `json:"roles"`
	}
	if json.Unmarshal(message, &m) != nil || len(m.Roles) == 0 {
		return nil
	}
	return m.Roles
}

// BroadcastToTenant queues a message for every open dashboard of a company,
// or those of the roles it names.
func (h *Hub) BroadcastToTenant(tenantID string, message []byte) {
	h.broadcast <- tenantMessage{tenantID: tenantID, message: message}
}

// ClientCount is the number of open connections, across all companies.
func (h *Hub) ClientCount() int {
	h.mutex.RLock()
	defer h.mutex.RUnlock()

	n := 0
	for _, clients := range h.tenants {
		n += len(clients)
	}
	return n
}
