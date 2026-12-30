// Package http is the integrations module's operations of the API: a company's keys, its
// webhooks and what these were sent. Each reads its request, calls one use case and writes
// the answer; who may call it is internal/web's router's to check, and again the use
// case's.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/app"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/versions"
)

// keys are the public API's (app.Keys).
type keys interface {
	List(ctx context.Context, tenantID uuid.UUID) ([]domain.Key, error)
	Create(ctx context.Context, by identity.Actor, name string) (string, domain.Key, error)
	Revoke(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// webhooks are the addresses that are told of a company's loads (app.Webhooks).
type webhooks interface {
	List(ctx context.Context, tenantID uuid.UUID) ([]domain.Listed, error)
	Get(ctx context.Context, tenantID, id uuid.UUID) (domain.Webhook, error)
	Create(ctx context.Context, by identity.Actor, url string, events []string) (uuid.UUID, error)
	Update(ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, c app.Change) error
	Pause(ctx context.Context, by identity.Actor, id uuid.UUID) error
	Resume(ctx context.Context, by identity.Actor, id uuid.UUID) error
	RollSecret(ctx context.Context, by identity.Actor, id uuid.UUID) (string, error)
	Delete(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// messages are what webhooks are sent (app.Webhooks).
type messages interface {
	Messages(ctx context.Context, tenantID, id uuid.UUID, page, length int) (app.MessagesPage, error)
	SendTest(ctx context.Context, by identity.Actor, id uuid.UUID) error
	SendAgain(ctx context.Context, by identity.Actor, id, message uuid.UUID) error
}

// Handler answers the operations.
type Handler struct {
	keys     keys
	webhooks webhooks
	messages messages
	site     string
}

// Deps are what a Handler needs.
type Deps struct {
	Keys     keys
	Webhooks webhooks
	Messages messages
	// Site is the address that the API is under.
	Site string
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{keys: d.Keys, webhooks: d.Webhooks, messages: d.Messages, site: d.Site}
}
