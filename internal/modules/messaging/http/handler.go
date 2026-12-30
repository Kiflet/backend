// Package http is the messaging module's operations of the API: the messages to every
// driver on the road, and sending one. Each reads its request, calls one use case and
// writes the answer; who may call it is internal/web's router's to check. A driver's
// app gets the messages with everything else that is new (the driver sync).
package http

import (
	"context"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// broadcasts are the messages to every driver on the road (app.Broadcasts).
type broadcasts interface {
	OnTheRoad(ctx context.Context, tenantID uuid.UUID) ([]domain.Recipient, error)
	Latest(ctx context.Context, tenantID uuid.UUID) ([]domain.Sent, error)
	Send(ctx context.Context, by identity.Actor, written string) (domain.Sent, error)
}

// Handler answers the operations.
type Handler struct {
	broadcasts broadcasts
	now        func() time.Time
}

// New makes a Handler.
func New(b broadcasts, now func() time.Time) *Handler { return &Handler{broadcasts: b, now: now} }

// ListBroadcasts is the page of messages to every driver: whom one would reach now, and
// those sent last.
func (h *Handler) ListBroadcasts(
	ctx context.Context, _ api.ListBroadcastsRequestObject,
) (api.ListBroadcastsResponseObject, error) {
	company := identity.PrincipalFrom(ctx).TenantID
	drivers, err := h.broadcasts.OnTheRoad(ctx, company)
	if err != nil {
		return nil, err
	}
	sent, err := h.broadcasts.Latest(ctx, company)
	if err != nil {
		return nil, err
	}
	now := h.now()
	out := api.ListBroadcasts200JSONResponse{
		QuickMessages: shipments.QuickMessages,
		Recipients:    make([]api.BroadcastRecipient, len(drivers)), Sent: make([]api.Broadcast, len(sent)),
	}
	for i, d := range drivers {
		out.Recipients[i] = api.BroadcastRecipient{
			Id: d.ID, Name: d.Name, Loads: d.Loads, BySms: d.ByText(now), LastSyncAt: apihttp.UTC(d.LastSyncAt),
			Connection: apihttp.Code(text.KindConnection, driversync.ConnectionAt(d.LastSyncAt, now)),
		}
	}
	for i, m := range sent {
		out.Sent[i] = api.Broadcast{
			Id: m.ID, Body: m.Body, Sender: m.Sender, At: m.At.UTC(), Drivers: m.Drivers, BySms: m.Texted,
		}
	}
	return out, nil
}

// SendBroadcast sends one.
func (h *Handler) SendBroadcast(
	ctx context.Context, r api.SendBroadcastRequestObject,
) (api.SendBroadcastResponseObject, error) {
	sent, err := h.broadcasts.Send(ctx, identity.ActorFrom(ctx), r.Body.Body)
	if err != nil {
		return nil, err
	}
	return api.SendBroadcast201JSONResponse{Drivers: sent.Drivers, BySms: sent.Texted}, nil
}
