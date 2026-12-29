// Package http is the notify module's side of the network: the operations of
// the API about texts and pushes, and the SMS provider's own calls. Each reads its
// request, calls one use case and writes the answer; who may call an operation
// is internal/web's router's to check.
package http

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
)

// textLog is a company's texts (app.Texts).
type textLog interface {
	Log(ctx context.Context, tenantID uuid.UUID, page, length int) ([]domain.LoggedText, int, error)
}

// textReports take what became of texts (app.Texts).
type textReports interface {
	Report(ctx context.Context, r notify.TextReport) (bool, error)
}

// inbox takes the texts sent to Kiflet (app.Inbox).
type inbox interface {
	Receive(ctx context.Context, in notify.ReceivedText) (notify.Handled, error)
}

// phones keep where to reach drivers' phones (app.Pushes).
type phones interface {
	Register(ctx context.Context, p notify.Phone) error
}

// Handler answers the operations.
type Handler struct {
	phones  phones
	log     textLog
	inbox   inbox
	number  string
	standIn bool
}

// Deps are what a Handler needs.
type Deps struct {
	Log    textLog
	Inbox  inbox
	Phones phones
	// Number is the one drivers text, if there is one.
	Number string
	// StandIn is set when the provider only pretends to send texts, which is
	// when the settings page may play a driver's phone.
	StandIn bool
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{phones: d.Phones, log: d.Log, inbox: d.Inbox, number: d.Number, standIn: d.StandIn}
}

// Callbacks answer the SMS provider's calls. They aren't of the API, so not in
// its specification (docs/architecture.md, section 11).
type Callbacks struct {
	reports textReports
	inbox   inbox
	secret  string
	standIn bool
	errs    apihttp.Errors
}

// CallbacksDeps are what Callbacks need.
type CallbacksDeps struct {
	Reports textReports
	Inbox   inbox
	// Secret is what the provider proves itself with. Without one, the calls
	// are open while the provider is a stand-in, and otherwise closed.
	Secret  string
	StandIn bool
	Log     *slog.Logger
}

// NewCallbacks makes Callbacks.
func NewCallbacks(d CallbacksDeps) *Callbacks {
	return &Callbacks{
		reports: d.Reports, inbox: d.Inbox, secret: d.Secret, standIn: d.StandIn, errs: apihttp.NewErrors(d.Log),
	}
}
