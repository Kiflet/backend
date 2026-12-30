package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/billing/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Jobs are what falls due, for the scheduler: each looks across every company, and does what
// it finds as that company's own work.
type Jobs struct {
	books  *Books
	ledger *Ledger
	people drivers
	office office
}

// NewJobs makes Jobs.
func NewJobs(books *Books, ledger *Ledger, people drivers, office office) *Jobs {
	return &Jobs{books: books, ledger: ledger, people: people, office: office}
}

// Run does them all: payments that the provider hasn't reported on, checkouts that nobody
// finished, plan invoices that nobody paid, renewals, the texts beyond a month's allowance
// and the reminders.
func (j *Jobs) Run(ctx context.Context) error {
	if err := j.ledger.AskAll(ctx); err != nil {
		return err
	}
	q, now := store.New(j.books.DB), j.books.Now()
	if err := q.ExpirePayments(ctx, now.Add(-domain.PromptLasts)); err != nil {
		return wrap(err, "expire payments")
	}
	if err := q.VoidLapsedPlanInvoices(ctx, now); err != nil {
		return wrap(err, "cancel offers that lapsed")
	}
	if err := j.Renew(ctx); err != nil {
		return err
	}
	if err := j.BillTexts(ctx); err != nil {
		return err
	}
	return j.Remind(ctx)
}

// each does something for each company. One that fails is said in the log and tried again the
// next time: it doesn't hold up the others.
func (j *Jobs) each(
	ctx context.Context, companies []uuid.UUID, doing string,
	do func(ctx context.Context, tx *database.Tx, a domain.Account) error,
) {
	for _, id := range companies {
		err := j.books.DB.InTx(database.ForCompany(ctx, id), func(ctx context.Context, tx *database.Tx) error {
			a, err := hold(ctx, tx, id)
			if err != nil {
				return err
			}
			return do(ctx, tx, a)
		})
		if err != nil {
			j.books.Log.ErrorContext(ctx, "bill a company", logger.Err(err),
				slog.String("doing", doing), slog.String("tenant", id.String()))
		}
	}
}

// Renew starts the next period for every company whose period has ended.
func (j *Jobs) Renew(ctx context.Context) error {
	due, err := store.New(j.books.DB).ListAccountsToRenew(ctx, new(j.books.Now()))
	if err != nil {
		return wrap(err, "the subscriptions to renew")
	}
	j.each(ctx, due, "renew a subscription", j.renew)
	return nil
}

func (j *Jobs) renew(ctx context.Context, tx *database.Tx, a domain.Account) error {
	q, now := store.New(tx), j.books.today()
	if !a.Renews(now) {
		return nil
	}
	unpaid, err := openInvoice(q.GetOpenRenewal(ctx, &a.ID))
	if err != nil || unpaid != nil {
		return err
	}
	// An unpaid upgrade was priced for the period that has ended.
	if err := q.VoidOpenPlanInvoices(ctx, &a.ID); err != nil {
		return wrap(err, "cancel an unpaid upgrade")
	}
	active, err := j.people.CountDrivers(ctx, tx, a.ID)
	if err != nil {
		return err
	}
	sub, draft, err := a.Renew(active, now)
	if err != nil {
		return err
	}
	if err := save(ctx, tx, a.ID, sub); err != nil {
		return err
	}
	a.Subscription = sub
	i, err := j.books.issue(ctx, tx, a, draft, uuid.Nil)
	if err != nil {
		return err
	}
	j.books.Audit.Write(ctx, tx, audit.Entry{
		Action: "subscription_renewed", EntityType: onInvoice, EntityID: i.ID,
		NewValue: map[string]any{"invoice": i.Number, "plan": i.Plan, "cycle": i.Cycle},
	}.By(identity.SystemActor(a.ID)))
	return nil
}

// BillTexts invoices, once a calendar month is over, the texts that each paying company sent
// beyond the month's allowance (domain.Account.UnsettledMonths).
func (j *Jobs) BillTexts(ctx context.Context) error {
	month := domain.StoredDay(domain.MonthStart(j.books.today()))
	due, err := store.New(j.books.DB).ListAccountsWithUnsettledTexts(ctx, &month)
	if err != nil {
		return wrap(err, "the companies whose texts aren't settled")
	}
	j.each(ctx, due, "bill a company's texts", j.billTexts)
	return nil
}

func (j *Jobs) billTexts(ctx context.Context, tx *database.Tx, a domain.Account) error {
	q, now := store.New(tx), j.books.today()
	if a.Settled(now) {
		return nil
	}
	for _, m := range a.UnsettledMonths(now) {
		sent, err := q.CountTextsSent(ctx, store.CountTextsSentParams{TenantID: &a.ID, Since: &m.Start, Until: &m.End})
		if err != nil {
			return wrap(err, "count a month's texts")
		}
		if d := a.Extra(m, sent, now); d != nil {
			if _, err := j.books.issue(ctx, tx, a, *d, uuid.Nil); err != nil {
				return err
			}
		}
	}
	month := domain.StoredDay(domain.MonthStart(now))
	err := q.SettleTexts(ctx, store.SettleTextsParams{ID: a.ID, SmsBilledMonth: &month})
	return wrap(err, "settle a company's texts")
}

// Remind sends the emails that are due: a trial that ends soon or has ended, a debt past its
// due date, a company gone read-only. Each is sent once.
func (j *Jobs) Remind(ctx context.Context) error {
	q, now, words := store.New(j.books.DB), j.books.Now(), j.books.Words
	trials, err := q.ListTrialsEnding(ctx, new(now.Add(domain.TrialReminder)))
	if err != nil {
		return wrap(err, "the trials that end")
	}
	for _, t := range trials {
		j.remind(ctx, t.ID, words.TrialEnds(accountOf(t), now))
	}
	debts, err := q.ListOverdueDebts(ctx, now)
	if err != nil {
		return wrap(err, "the debts that are overdue")
	}
	for _, d := range debts {
		j.remind(ctx, database.OrZero(d.TenantID), words.Owes(invoiceOf(d), now))
	}
	return nil
}

func (j *Jobs) remind(ctx context.Context, company uuid.UUID, r domain.Reminder) {
	err := j.books.DB.InTx(database.ForCompany(ctx, company), func(ctx context.Context, tx *database.Tx) error {
		first, err := store.New(tx).AddNotice(ctx, store.AddNoticeParams{
			TenantID: company, Kind: r.Kind, Episode: r.Episode,
		})
		if err != nil || first == 0 {
			return wrap(err, "note a reminder")
		}
		return j.books.email(ctx, tx, company, r.Email)
	})
	if err != nil {
		j.books.Log.ErrorContext(ctx, "remind a company", logger.Err(err),
			slog.String("tenant", company.String()), slog.String("kind", r.Kind))
	}
}

// CheckUsage tells the offices of the companies that use most of their driver places or of
// the month's texts (domain.Use.Alerts).
func (j *Jobs) CheckUsage(ctx context.Context) error {
	now := j.books.today()
	near, err := store.New(j.books.DB).ListAccountsNearLimits(ctx, domain.MonthStart(now))
	if err != nil {
		return wrap(err, "the companies near their limits")
	}
	if len(near) == 0 {
		return nil
	}
	return j.books.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		for _, r := range near {
			use := domain.Use{
				Company: r.ID, Plan: r.Plan, ActiveDrivers: r.ActiveDrivers, Drivers: r.MaxDrivers,
				Texts: r.SmsMonthQuota, Sent: r.TextsSent, PeriodStart: r.PeriodStart,
			}
			for _, a := range use.Alerts(now) {
				if err := j.office.Raise(ctx, tx, a); err != nil {
					return fmt.Errorf("tell a company of its limits: %w", err)
				}
			}
		}
		return nil
	})
}
