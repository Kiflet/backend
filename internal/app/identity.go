package app

import (
	"context"
	"log/slog"
	"time"

	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	billingdomain "github.com/kiflet/backend/internal/modules/billing/domain"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	reportsdomain "github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
)

// identityModule is what of the identity module needs billing and the companies' data: signing
// up and the office's team. It is made after them.
type identityModule struct {
	team       *identityapp.Team
	signUp     *identityapp.SignUp
	operations *identityhttp.Handler
}

func newIdentity(
	cfg *config.Config, pool *database.Pool, mods modules, data dataModule, cookies identityhttp.Cookies,
	log *slog.Logger,
) identityModule {
	m := identityModule{
		team: identityapp.NewTeam(identityapp.TeamDeps{
			DB: pool, Accounts: mods.accounts, Access: mods.access, Companies: mods.companies,
			Standing: mods.plans, Audit: mods.audit, Texts: mods.texts, Names: names(cfg),
		}),
		signUp: identityapp.NewSignUp(identityapp.SignUpDeps{
			DB: pool, Accounts: mods.accounts, Access: mods.access, Companies: mods.companies,
			Billing: mods.billing.plans, Plans: signUpPlans(), Log: log,
		}),
	}
	m.operations = identityhttp.New(identityhttp.Deps{
		Access: mods.access, Sessions: mods.sessions, Team: m.team, Details: data.people, SignUp: m.signUp,
		Options: signUpOptions(), Frame: frame(cfg, mods), Cookies: cookies, Site: cfg.PublicURL,
	})
	return m
}

// signUpPlans are the plans a company can sign up to.
func signUpPlans() identitydomain.Plans {
	trial, _ := billingdomain.PlanOf(billingdomain.Trial)
	out := identitydomain.Plans{
		Trial: trial.Code, TrialDays: billingdomain.TrialDays, TrialDrivers: trial.Drivers,
		Cycles: billingdomain.Cycles,
	}
	for _, p := range billingdomain.AtSignUp() {
		out.Offered = append(out.Offered, p.Code)
	}
	return out
}

// signUpOptions are what the form for signing up offers.
func signUpOptions() api.GetSignupOptions200JSONResponse {
	out := api.GetSignupOptions200JSONResponse{TrialDays: billingdomain.TrialDays}
	for _, town := range geo.Places() {
		out.Towns = append(out.Towns, town.Name)
	}
	for _, p := range billingdomain.AtSignUp() {
		out.Plans = append(out.Plans, api.PlanOption{
			Code: p.Code, Name: p.Name, MaxDrivers: int(p.Drivers), SmsIncluded: int(p.Texts),
			MonthlySantim: p.Monthly, AnnualSantim: billingdomain.PeriodPrice(p.Monthly, billingdomain.Annual),
		})
	}
	return out
}

// frame is what billing, alerts and support say in the dashboard's frame.
func frame(cfg *config.Config, mods modules) identityhttp.Frame {
	return identityhttp.Frame{
		Standing: func(p *identity.Principal) *api.Standing {
			return new(billinghttp.StandingJSON(billingdomain.StandingFor(p, time.Now()), p.CanManageCompany()))
		},
		Alerts: func(ctx context.Context, p *identity.Principal) (int, error) {
			return mods.alerts.inbox.Unread(ctx, p.TenantID, p.UserID)
		},
		Questions: mods.tickets.Waiting,
		Simulated: simulated(cfg, mods.billing.providers),
		Zone:      cfg.Timezone,
	}
}

// simulated is what only pretends to work on this server.
func simulated(cfg *config.Config, pays billingapp.Providers) []string {
	var out []string
	if cfg.SMS.Provider == config.Mock {
		out = append(out, reportsdomain.SMS)
	}
	if cfg.Mail.Provider == config.Mock {
		out = append(out, reportsdomain.Email)
	}
	if pays.Mock() {
		out = append(out, reportsdomain.Payments)
	}
	return out
}
