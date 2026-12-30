// Package live writes the live updates (api/asyncapi/live.yaml): short messages which
// say to a company's dashboards that something changed, for them to fetch it again.
// How a message gets to the dashboards, on whichever instance they are, is
// internal/app's.
package live

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/pkg/logger"
)

// Kind is what changed.
type Kind string

// The kinds of update.
const (
	Shipment  Kind = "shipment"
	Locations Kind = "locations"
	Alert     Kind = "alert"
	Payment   Kind = "payment"
	Invoice   Kind = "invoice"
)

// Carrier gets a message to a company's dashboards, whichever instance they are on.
type Carrier interface {
	BroadcastToTenant(tenantID string, message []byte)
}

// Update is what a company's dashboards are told.
type Update struct {
	Data any `json:"data"`
	// Roles are the only ones that are told; without any, everyone is.
	Roles []string `json:"roles,omitempty"`
	Kind  Kind     `json:"type"`
}

// Updates sends updates.
type Updates struct {
	carrier Carrier
	log     *slog.Logger
}

// New makes Updates.
func New(carrier Carrier, log *slog.Logger) *Updates { return &Updates{carrier: carrier, log: log} }

// Send tells a company's dashboards. Nothing waits for them, so what goes wrong is only
// said in the log.
func (u *Updates) Send(ctx context.Context, company uuid.UUID, update Update) {
	message, err := json.Marshal(update)
	if err != nil {
		u.log.ErrorContext(ctx, "write a live update", logger.Err(err), slog.String("type", string(update.Kind)))
		return
	}
	u.carrier.BroadcastToTenant(company.String(), message)
}
