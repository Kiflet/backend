// Package http is the billing module's side of the network: the operations of the API about
// what companies pay for, the payment providers' own calls, and the pages that play a
// provider while payments are simulated. Each reads its request, calls one use case and
// writes the answer; who may call an operation is internal/web's router's to check, and
// again the use case's.
package http

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// plans are what a company does about what it pays for (app.Plans).
type plans interface {
	Overview(ctx context.Context, by identity.Actor) (app.Overview, error)
	Choose(ctx context.Context, by identity.Actor, c domain.Choice) (app.Chosen, error)
	StopRenewal(ctx context.Context, by identity.Actor) (string, error)
	ResumeRenewal(ctx context.Context, by identity.Actor) (string, error)
}

// invoices are a company's (app.Invoices).
type invoices interface {
	Get(ctx context.Context, by identity.Actor, id uuid.UUID) (app.Detail, error)
	Pay(ctx context.Context, by app.Payer, invoice uuid.UUID, provider string) (app.Started, error)
}

// paid are a company's payments (app.Ledger).
type paid interface {
	Payment(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Payment, error)
}

// usage is what a company uses (app.Usage).
type usage interface {
	Of(ctx context.Context, company uuid.UUID) (app.Used, error)
}

// operator is what the platform's does about the companies' money (app.Operator).
type operator interface {
	Money(ctx context.Context, by identity.Actor) (app.Money, error)
	Invoice(ctx context.Context, by identity.Actor, id uuid.UUID) (app.Detail, error)
	MarkPaid(ctx context.Context, by identity.Actor, invoice uuid.UUID, reference, note string) error
	MarkRefunded(ctx context.Context, by identity.Actor, payment uuid.UUID, reference string) error
	CancelInvoice(ctx context.Context, by identity.Actor, invoice uuid.UUID, reason string) error
}

// accounts are the companies, and what the platform's operator does about one (app.Operator).
type accounts interface {
	Companies(ctx context.Context, by identity.Actor, search string) (domain.CompanyList, error)
	Company(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Company, error)
	InvoicesOf(ctx context.Context, by identity.Actor, company uuid.UUID) ([]domain.Invoice, error)
	ExtendTrial(ctx context.Context, by identity.Actor, company uuid.UUID, days int) error
	SetOffer(ctx context.Context, by identity.Actor, company uuid.UUID, terms domain.Offer) error
	WithdrawOffer(ctx context.Context, by identity.Actor, company uuid.UUID) error
}

// companies are suspended and restored by the tenancy module (tenancy/app.Companies).
type companies interface {
	SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error
}

// tickets are the companies' questions, as the support module has them (support/http.Handler).
type tickets interface {
	Of(ctx context.Context, company uuid.UUID) ([]api.TicketSummary, error)
}

// Handler answers the operations.
type Handler struct{ Deps }

// Deps are what a Handler needs.
type Deps struct {
	Plans    plans
	Invoices invoices
	Payments paid
	Usage    usage
	Operator operator
	// Accounts, Companies and Tickets are for the operator's pages of the companies.
	Accounts  accounts
	Companies companies
	Tickets   tickets
	// Providers are the ways to pay but for a bank transfer, whose details are BankDetails;
	// "" when transfers aren't accepted.
	Providers   app.Providers
	BankDetails string
	// SupportEmail is where questions about an invoice go.
	SupportEmail string
	// Sandbox is the address of the provider sandbox; "" without one.
	Sandbox string
	Now     func() time.Time
}

// New makes a Handler.
func New(d Deps) *Handler { return &Handler{d} }

// simulated says whether no money moves on this server.
func (h *Handler) simulated() bool { return h.Sandbox != "" || h.Providers.Mock() }
