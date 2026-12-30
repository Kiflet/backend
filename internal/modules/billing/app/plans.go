package app

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
)

// Plans are what a company does about what it pays for: see it, change it, stop it
// renewing (FR-043).
type Plans struct {
	books  *Books
	people drivers
}

// NewPlans makes Plans.
func NewPlans(books *Books, people drivers) *Plans { return &Plans{books: books, people: people} }

// Overview is a company's billing page.
type Overview struct {
	Account  domain.Account
	Standing domain.Standing
	// Running is a paid period that runs now, and Ending one whose renewal was turned off.
	Running bool
	Ending  bool
	Offers  []domain.PlanOffer
	// Invoices are the latest, newest first.
	Invoices []domain.Invoice
}

// ToPay are the invoices that wait to be paid, oldest first.
func (o Overview) ToPay() []domain.Invoice {
	var out []domain.Invoice
	for _, i := range slices.Backward(o.Invoices) {
		if i.Status == domain.InvoiceOpen {
			out = append(out, i)
		}
	}
	return out
}

// Current is the plan that the company pays for now; nil on a trial, or once it has ended.
func (o Overview) Current() *domain.PlanOffer {
	i := slices.IndexFunc(o.Offers, func(p domain.PlanOffer) bool { return p.Current })
	if i < 0 {
		return nil
	}
	return &o.Offers[i]
}

// Overview is what the billing page shows.
func (p *Plans) Overview(ctx context.Context, by identity.Actor) (Overview, error) {
	const mostInvoices = 50
	if !by.CanManageCompany() {
		return Overview{}, identity.ErrNotAllowed
	}
	a, err := read(ctx, p.books.DB, by.TenantID)
	if err != nil {
		return Overview{}, err
	}
	s, err := p.situation(ctx, p.books.DB, a)
	if err != nil {
		return Overview{}, err
	}
	rows, err := store.New(p.books.DB).ListInvoices(ctx, store.ListInvoicesParams{TenantID: &a.ID, Limit: mostInvoices})
	if err != nil {
		return Overview{}, wrap(err, "a company's invoices")
	}
	running := a.Running(s.Now)
	return Overview{
		Account: a, Standing: domain.StandingOf(a.Paying(s.Debt), s.Now),
		Running: running, Ending: running && a.StoppedAt != nil,
		Offers: s.Offers(), Invoices: invoicesOf(rows),
	}, nil
}

// situation is what a choice of plan is judged by.
func (p *Plans) situation(ctx context.Context, conn database.Conn, a domain.Account) (domain.Situation, error) {
	s := domain.Situation{Account: a, Now: p.books.today()}
	var err error
	if s.ActiveDrivers, err = p.people.CountDrivers(ctx, conn, a.ID); err != nil {
		return s, err
	}
	if s.Debt, err = oldestDebt(ctx, conn, a.ID); err != nil {
		return s, err
	}
	s.Open, err = openInvoice(store.New(conn).GetOpenPlanInvoice(ctx, &a.ID))
	return s, err
}

// Chosen is what came of a choice of plan: an invoice to pay, or a change that is made now
// or at the end of the period, which the message says.
type Chosen struct {
	Invoice *domain.Invoice
	Message string
}

// Choose changes a company's plan, or how often it is billed (domain.Situation.Choose).
func (p *Plans) Choose(ctx context.Context, by identity.Actor, c domain.Choice) (Chosen, error) {
	if !by.CanManageCompany() {
		return Chosen{}, identity.ErrNotAllowed
	}
	var out Chosen
	err := p.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		a, err := hold(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		s, err := p.situation(ctx, tx, a)
		if err != nil {
			return err
		}
		o, err := s.Choose(c)
		if err != nil {
			return err
		}
		out = Chosen{Invoice: o.Waiting, Message: o.Message}
		issued, err := p.carryOut(ctx, tx, by, a, c, o)
		if issued != nil {
			out.Invoice = issued
		}
		return err
	})
	if err != nil {
		return Chosen{}, err
	}
	return out, nil
}

// ChoosePlan is Choose for a company that is signing up. It is the ID of the invoice to pay.
func (p *Plans) ChoosePlan(
	ctx context.Context, admin *identity.Principal, plan, cycle string, from identity.ClientInfo,
) (uuid.UUID, error) {
	by := admin.Actor(identity.SourceDashboard, from.IP, from.UserAgent)
	chosen, err := p.Choose(ctx, by, domain.Choice{Plan: plan, Cycle: cycle})
	if err != nil || chosen.Invoice == nil {
		return uuid.Nil, err
	}
	return chosen.Invoice.ID, nil
}

// carryOut does what a choice came to, and is the invoice that it issued, if any.
func (p *Plans) carryOut(
	ctx context.Context, tx *database.Tx, by identity.Actor, a domain.Account, c domain.Choice, o domain.Outcome,
) (*domain.Invoice, error) {
	if o.Lapse {
		if err := store.New(tx).VoidOpenPlanInvoices(ctx, &a.ID); err != nil {
			return nil, wrap(err, "cancel an earlier choice's invoice")
		}
	}
	if o.Save != nil {
		if err := save(ctx, tx, a.ID, *o.Save); err != nil {
			return nil, err
		}
	}
	var issued *domain.Invoice
	if o.Issue != nil {
		i, err := p.books.issue(ctx, tx, a, *o.Issue, by.UserID)
		if err != nil {
			return nil, err
		}
		issued = &i
	}
	if o.Change == domain.Downgrade {
		said := p.books.Words.Downgraded(a, by.Name, o, c.Cycle)
		if err := p.books.email(ctx, tx, a.ID, said); err != nil {
			return nil, err
		}
	}
	if o.Change != "" {
		p.books.Audit.Write(ctx, tx, audit.Entry{
			Action: "plan_chosen", EntityType: audit.OnCompany, EntityID: a.ID,
			OldValue: map[string]any{"plan": a.Plan, "cycle": a.Cycle},
			NewValue: map[string]any{"plan": c.Plan, "cycle": c.Cycle, "change": o.Change},
		}.By(by))
	}
	return issued, nil
}

// StopRenewal turns a company's renewal off (domain.Account.StopRenewal). It is what to say
// about that.
func (p *Plans) StopRenewal(ctx context.Context, by identity.Actor) (string, error) {
	if !by.CanManageCompany() {
		return "", identity.ErrNotAllowed
	}
	var said string
	err := p.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		a, err := hold(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		q := store.New(tx)
		unpaid, err := openInvoice(q.GetOpenRenewal(ctx, &a.ID))
		if err != nil {
			return err
		}
		sub, err := a.StopRenewal(unpaid, p.books.today())
		if err != nil {
			return err
		}
		change := map[string]any{"ends": database.OrZero(sub.PeriodEnd)}
		if unpaid != nil {
			if _, err := q.VoidInvoice(ctx, store.VoidInvoiceParams{ID: unpaid.ID, TenantID: &a.ID}); err != nil {
				return wrap(err, "cancel a renewal's invoice")
			}
			change["invoice_voided"] = unpaid.Number
		}
		if err := save(ctx, tx, a.ID, sub); err != nil {
			return err
		}
		p.books.Audit.Write(ctx, tx, audit.Entry{
			Action: "renewal_cancelled", EntityType: audit.OnCompany, EntityID: a.ID,
			OldValue: map[string]any{"plan": a.Plan, "period_end": database.OrZero(a.PeriodEnd)}, NewValue: change,
		}.By(by))
		var email domain.Email
		said, email = p.books.Words.Stopped(a, by.Name, sub, unpaid)
		return p.books.email(ctx, tx, a.ID, email)
	})
	return said, err
}

// ResumeRenewal turns it back on while the period still runs. It is what to say about that.
func (p *Plans) ResumeRenewal(ctx context.Context, by identity.Actor) (string, error) {
	if !by.CanManageCompany() {
		return "", identity.ErrNotAllowed
	}
	var said string
	err := p.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		a, err := hold(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		sub, err := a.ResumeRenewal(p.books.today())
		if err != nil {
			return err
		}
		if err := save(ctx, tx, a.ID, sub); err != nil {
			return err
		}
		p.books.Audit.Write(ctx, tx, audit.Entry{
			Action: "renewal_resumed", EntityType: audit.OnCompany, EntityID: a.ID,
			NewValue: map[string]any{"plan": a.Plan, "renews": database.OrZero(a.PeriodEnd)},
		}.By(by))
		said = p.books.Words.Resumed(a)
		return nil
	})
	return said, err
}
