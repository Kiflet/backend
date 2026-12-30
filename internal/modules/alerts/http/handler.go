// Package http is the alerts module's operations of the API: the office's list, when the
// company is alerted, and who gets a copy. Each reads its request, calls one use case and
// writes the answer; who may call it is internal/web's router's to check.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/app"
	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/versions"
)

// inbox is the office's list of alerts (app.Inbox).
type inbox interface {
	Page(ctx context.Context, tenantID uuid.UUID, asked app.Asked) (app.Page, error)
	// Open are the newest of the open alerts, and how many there are in all.
	Open(ctx context.Context, tenantID uuid.UUID, most int) ([]domain.Listed, int, error)
	MarkSeen(ctx context.Context, by identity.Actor) error
	Resolve(ctx context.Context, by identity.Actor, id uuid.UUID, note string) error
}

// settings are when a company is alerted, and who gets a copy (app.Settings).
type settings interface {
	Rules(ctx context.Context, tenantID uuid.UUID) (domain.Rules, int32, error)
	SetRules(ctx context.Context, by identity.Actor, expected versions.Expected, to domain.Rules) error
	Recipients(ctx context.Context, tenantID uuid.UUID) ([]domain.Recipient, error)
	SetRecipients(ctx context.Context, by identity.Actor, changes []domain.RecipientChange) error
	Emailed(ctx context.Context, by identity.Actor) ([]string, error)
	SetEmailed(ctx context.Context, by identity.Actor, types []string) ([]string, error)
}

// Handler answers the operations.
type Handler struct {
	inbox    inbox
	settings settings
}

// New makes a Handler.
func New(i inbox, s settings) *Handler { return &Handler{inbox: i, settings: s} }
