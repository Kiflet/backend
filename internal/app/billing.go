package app

import (
	"log/slog"
	"net/http"
	"time"

	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	billingdomain "github.com/kiflet/backend/internal/modules/billing/domain"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/pkg/payments"
)

// billingModule is what companies pay for, and its operations.
type billingModule struct {
	plans      *billingapp.Plans
	ledger     *billingapp.Ledger
	jobs       *billingapp.Jobs
	operator   *billingapp.Operator
	usage      *billingapp.Usage
	providers  billingapp.Providers
	operations *billinghttp.Handler
	// callbacks answer the providers' calls, by the provider's code, and simulator plays the
	// providers; nil unless payments are simulated.
	callbacks map[string]http.Handler
	simulator *billinghttp.Simulator
}

// newBilling makes the billing module. What a company may do on its plan is said before the
// other modules are made (modules.plans), since they ask it.
func newBilling(
	cfg *config.Config, pool *database.Pool, mods modules, updates *live.Updates, pays []payments.Provider,
	log *slog.Logger,
) billingModule {
	log = component(log, "billing")
	books := billingapp.NewBooks(billingapp.BooksDeps{
		DB: pool, Audit: mods.audit, Emails: mods.emails, Dashboards: updates, Providers: pays,
		Words: billingdomain.Words{
			Product: cfg.AppName, Site: cfg.PublicURL, BankDetails: cfg.Payments.BankDetails, Zone: cfg.Timezone,
		},
		Now: time.Now, Log: log,
	})
	ledger := billingapp.NewLedger(books)
	m := billingModule{
		plans: billingapp.NewPlans(books, mods.users), ledger: ledger, providers: pays,
		jobs:     billingapp.NewJobs(books, ledger, mods.users, mods.alerts.alerts),
		operator: billingapp.NewOperator(books),
		usage: billingapp.NewUsage(billingapp.UsageDeps{
			DB: pool, People: mods.users, Vehicles: fleetapp.Fleet{}, Loads: mods.shipments, Texts: mods.texts,
			Today: func() time.Time { return time.Now().In(cfg.Timezone) },
		}),
		callbacks: billinghttp.Callbacks(pays, ledger, log),
	}
	m.operations = billinghttp.New(billinghttp.Deps{
		Plans: m.plans, Invoices: billingapp.NewInvoices(books), Payments: ledger, Usage: m.usage,
		Operator: m.operator, Accounts: m.operator, Companies: mods.companies, Tickets: newSupport(cfg, mods),
		Providers: m.providers, BankDetails: cfg.Payments.BankDetails, SupportEmail: cfg.Support.Email,
		Sandbox: cfg.SandboxURL, Now: time.Now,
	})
	if m.providers.Mock() {
		login := cfg.Payments.CBEBirr
		m.simulator = billinghttp.NewSimulator(billinghttp.SimulatorDeps{
			Ledger: ledger, Providers: pays, Product: cfg.AppName,
			Username: login.CallbackUsername, Password: login.CallbackPassword, Now: time.Now, Log: log,
		})
	}
	return m
}

// readOnly says whether a person's company hasn't paid, so that it can't take on new work.
func readOnly(p *identity.Principal) bool { return billingdomain.StandingFor(p, time.Now()).ReadOnly() }
