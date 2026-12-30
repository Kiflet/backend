package http

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// somePhone pays where the payer's own isn't known.
const somePhone = "0911000000"

//go:embed pages/*.html
var pageFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"birr": func(santim int64) string { return "ETB\u00a0" + payments.FormatETB(santim) },
}).ParseFS(pageFiles, "pages/*.html"))

// prompts are what the simulated pages read and settle (app.Ledger).
type prompts interface {
	payments.Ledger
	Prompt(ctx context.Context, reference string) (domain.Payment, payments.Provider, error)
}

// Simulator plays the payment providers while payments are simulated: a checkout page, and
// CBE Birr's app and servers. What it plays reaches Kiflet as a real provider's calls do,
// signed or signed in, through the same handler.
type Simulator struct{ SimulatorDeps }

// SimulatorDeps are what a Simulator needs.
type SimulatorDeps struct {
	Ledger    prompts
	Providers app.Providers
	// Product is what Kiflet calls itself.
	Product string
	// Username and Password are what CBE Birr's servers sign in with.
	Username string
	Password string
	Now      func() time.Time
	Log      *slog.Logger
}

// NewSimulator makes a Simulator.
func NewSimulator(d SimulatorDeps) *Simulator { return &Simulator{d} }

// checkoutPage is what the page that plays a provider's checkout shows.
type checkoutPage struct {
	App   string
	Label string
	Pay   domain.Payment
}

// Checkout plays a provider's payment page.
func (s *Simulator) Checkout(w http.ResponseWriter, r *http.Request) {
	p, provider, err := s.Ledger.Prompt(r.Context(), r.PathValue("reference"))
	if err != nil {
		s.failed(w, r, err)
		return
	}
	s.show(w, r, "checkout.html", checkoutPage{App: s.Product, Label: provider.Label(), Pay: p})
}

// Answer pays or cancels there, as the provider would: it sends Kiflet a signed
// notification, then the payer back to the payment's page.
func (s *Simulator) Answer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, provider, err := s.Ledger.Prompt(ctx, r.PathValue("reference"))
	if err != nil {
		s.failed(w, r, err)
		return
	}
	mock, ok := provider.(*payments.Mock)
	if !ok {
		http.NotFound(w, r)
		return
	}
	n := payments.Notification{
		Reference: p.Reference, ProviderRef: database.OrZero(p.ProviderRef), Status: payments.StatusFailed,
		Amount: p.Amount,
	}
	if r.PostFormValue("answer") == "approve" {
		n.Status = payments.StatusPaid
	}
	form := url.Values{
		"reference": {n.Reference}, "provider_ref": {n.ProviderRef}, "status": {n.Status},
		"amount": {strconv.FormatInt(n.Amount, 10)}, "signature": {mock.Sign(n)},
	}
	_, err = post(ctx, mock.Handler(s.Ledger, refuse(s.Log)), call{
		path: "/notify", contentType: "application/x-www-form-urlencoded", body: []byte(form.Encode()),
	})
	if err != nil {
		s.failed(w, r, fmt.Errorf("the notification: %w", err))
		return
	}
	http.Redirect(w, r, "/app/billing/payments/"+p.ID.String(), http.StatusSeeOther)
}

// show answers with one of the pages.
func (s *Simulator) show(w http.ResponseWriter, r *http.Request, name string, shown any) {
	var page bytes.Buffer
	if err := pages.ExecuteTemplate(&page, name, shown); err != nil {
		s.Log.ErrorContext(r.Context(), "render a simulated payment page", logger.Err(err), slog.String("page", name))
		http.Error(w, "The page could not be shown.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = page.WriteTo(w) //nolint:errcheck // the browser has gone: no one is left to tell
}

// failed says why a page can't go on.
func (s *Simulator) failed(w http.ResponseWriter, r *http.Request, err error) {
	if said, ok := apperror.As(err); ok {
		http.Error(w, said.Message, said.Kind.HTTPStatus())
		return
	}
	s.Log.ErrorContext(r.Context(), "simulated payment", logger.Err(err), slog.String("path", apihttp.LogPath(r)))
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// call is what a provider's server sends to Kiflet.
type call struct {
	path        string
	contentType string
	body        []byte
	username    string
	password    string
}

// post makes a provider's call to its handler here, without the network, and is what it was
// answered. Any answer but 200 is an error.
func post(ctx context.Context, to http.Handler, c call) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.path, bytes.NewReader(c.body))
	if err != nil {
		return nil, fmt.Errorf("call %s: %w", c.path, err)
	}
	r.Header.Set("Content-Type", c.contentType)
	if c.username != "" || c.password != "" {
		r.SetBasicAuth(c.username, c.password)
	}
	w := &answer{header: http.Header{}, code: http.StatusOK}
	to.ServeHTTP(w, r)
	if w.code != http.StatusOK {
		return nil, fmt.Errorf("%s was answered %d: %s", c.path, w.code, strings.TrimSpace(w.body.String()))
	}
	return w.body.Bytes(), nil
}

// answer is an http.ResponseWriter that keeps the answer.
type answer struct {
	header  http.Header
	code    int
	written bool
	body    bytes.Buffer
}

func (a *answer) Header() http.Header { return a.header }

func (a *answer) Write(b []byte) (int, error) {
	a.written = true
	return a.body.Write(b)
}

func (a *answer) WriteHeader(code int) {
	if !a.written {
		a.code, a.written = code, true
	}
}
