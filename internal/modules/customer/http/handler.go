// Package http is the customer module's operations of the API: tracking a load by its
// number, listing a phone's loads, and confirming a delivery through the link texted
// with it. Whoever calls them has no account, and reads the answer, and what went
// wrong, in the language of their page.
package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// tracking follows a load by its number (app.Tracking).
type tracking interface {
	Track(ctx context.Context, number, lang string) (*domain.Tracking, error)
}

// lookups list a phone's loads (app.Lookups).
type lookups interface {
	AskCode(ctx context.Context, written, lang string) (string, error)
	Verify(ctx context.Context, written, code string) (app.Pass, error)
	Loads(ctx context.Context, token string) (number string, loads []shipments.PhoneShipment, err error)
}

// confirmations are what a delivery's link opens (app.Confirmations).
type confirmations interface {
	Delivery(ctx context.Context, token string) (*domain.Delivery, error)
	Answer(ctx context.Context, token string, answer domain.Answer) error
	Picture(ctx context.Context, token string, n int) (proof.Picture, error)
}

// Handler answers the operations.
type Handler struct {
	tracking      tracking
	lookups       lookups
	confirmations confirmations
	secure        bool
}

// Deps are what a Handler needs.
type Deps struct {
	Tracking      tracking
	Lookups       lookups
	Confirmations confirmations
	// SecureCookies is whether the site is on HTTPS, as everywhere but in
	// development.
	SecureCookies bool
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{tracking: d.Tracking, lookups: d.Lookups, confirmations: d.Confirmations, secure: d.SecureCookies}
}

// chosen is the language that a page asks for with ?lang=, or "" for none that we
// have.
func chosen[T ~string](lang *T) string {
	if lang == nil || !text.Valid(string(*lang)) {
		return ""
	}
	return string(*lang)
}

// languageOf is the language to answer in when there is no company to go by: the one
// chosen, or else the browser's.
func languageOf[T ~string](ctx context.Context, lang *T) string {
	if c := chosen(lang); c != "" {
		return c
	}
	return apihttp.Language(ctx)
}

// carrier is the company that carries a load.
func carrier(name, phone string) api.Carrier { return api.Carrier{Name: name, Phone: phone} }

// status is a load's status in the customer's words.
func status(lang, code string) api.CodeLabel {
	return api.CodeLabel{Code: code, Label: text.Status(lang, code)}
}

func valueOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
