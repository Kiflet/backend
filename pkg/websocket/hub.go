package websocket

import (
	"encoding/json"
	"maps"
	"slices"
	"sync"

	"github.com/rs/zerolog"

	"github.com/kiflet/backend/pkg/metrics"
)

// Hub sends each company's live updates to that company's open dashboards,
// and to nobody else's.
type Hub struct {
	Register   chan *Client
	Unregister chan *Client

	broadcast chan tenantMessage
	changed   chan struct{}
	mutex     sync.RWMutex
	tenants   map[string]map[*Client]bool // each company's clients, by tenant ID
	logger    zerolog.Logger
}

type tenantMessage struct {
	tenantID string
	message  []byte
}

func NewHub(logger zerolog.Logger) *Hub {
	return &Hub{
		Register:   make(chan *Client),
		Unregister: make(chan *Client),
		broadcast:  make(chan tenantMessage, 512),
		changed:    make(chan struct{}, 1),
		tenants:    make(map[string]map[*Client]bool),
		logger:     logger,
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.Register:
			h.registerClient(client)

		case client := <-h.Unregister:
			h.unregisterClient(client)

		case msg := <-h.broadcast:
			h.send(msg)
		}
	}
}

func (h *Hub) registerClient(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.tenants[client.TenantID]
	if clients == nil {
		clients = make(map[*Client]bool)
		h.tenants[client.TenantID] = clients
		h.signal()
	}
	if clients[client] {
		return
	}
	clients[client] = true
	metrics.WebSocketConnections.Inc()

	h.logger.Info().
		Str("user_id", client.UserID).
		Str("tenant_id", client.TenantID).
		Msg("WebSocket client connected")
}

func (h *Hub) unregisterClient(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.tenants[client.TenantID]
	if !clients[client] {
		return
	}
	delete(clients, client)
	if len(clients) == 0 {
		delete(h.tenants, client.TenantID)
		h.signal()
	}
	close(client.Send)
	metrics.WebSocketConnections.Dec()

	h.logger.Info().
		Str("user_id", client.UserID).
		Str("tenant_id", client.TenantID).
		Msg("WebSocket client disconnected")
}

// signal says that the companies connected have changed; one is enough
// however many did.
func (h *Hub) signal() {
	select {
	case h.changed <- struct{}{}:
	default:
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
		if roles != nil && !slices.Contains(roles, client.Role) {
			continue
		}
		select {
		case client.Send <- msg.message:
		default:
			h.logger.Warn().
				Str("user_id", client.UserID).
				Msg("Client send buffer full, skipping message")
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
