package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/kiflet/backend/internal/model"
	alertsapp "github.com/kiflet/backend/internal/modules/alerts/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/internal/web"
	"github.com/kiflet/backend/pkg/payments"
)

// identityModule is what of the identity module needs billing, which is still
// in internal/service: signing up and the office's team. It is made after it.
type identityModule struct {
	team       *identityapp.Team
	signUp     *identityapp.SignUp
	operations *identityhttp.Handler
}

func newIdentity(
	cfg *config.Config, pool *database.Pool, mods modules, svc *service.Services, cookies identityhttp.Cookies,
	log *slog.Logger,
) identityModule {
	m := identityModule{
		team: identityapp.NewTeam(identityapp.TeamDeps{
			DB: pool, Accounts: mods.accounts, Access: mods.access, Companies: mods.companies,
			Standing: svc.ForIdentity, Audit: mods.audit, Texts: mods.texts, Names: names(cfg),
		}),
		signUp: identityapp.NewSignUp(identityapp.SignUpDeps{
			DB: pool, Accounts: mods.accounts, Access: mods.access, Companies: mods.companies,
			Billing: svc.ForIdentity, Plans: signUpPlans(), Log: log,
		}),
	}
	m.operations = identityhttp.New(identityhttp.Deps{
		Access: mods.access, Sessions: mods.sessions, Team: m.team, Details: svc.Data, SignUp: m.signUp,
		Options: signUpOptions(), Frame: frame(cfg, svc, mods.alerts.inbox), Cookies: cookies, Site: cfg.PublicURL,
	})
	return m
}

// signUpPlans are the plans a company can sign up to.
func signUpPlans() identitydomain.Plans {
	trial, _ := model.PlanByCode(model.PlanTrial)
	out := identitydomain.Plans{
		Trial: trial.Code, TrialDays: model.TrialDays, TrialDrivers: trial.MaxDrivers,
		Cycles: []string{model.CycleMonthly, model.CycleAnnual},
	}
	for _, p := range service.SignupPlans() {
		out.Offered = append(out.Offered, p.Code)
	}
	return out
}

// signUpOptions are what the form for signing up offers.
func signUpOptions() api.GetSignupOptions200JSONResponse {
	out := api.GetSignupOptions200JSONResponse{TrialDays: model.TrialDays}
	for _, town := range geo.Places() {
		out.Towns = append(out.Towns, town.Name)
	}
	const santim = 100 // in a birr
	for _, p := range service.SignupPlans() {
		out.Plans = append(out.Plans, api.PlanOption{
			Code: p.Code, Name: p.Name, MaxDrivers: int(p.MaxDrivers), SmsIncluded: int(p.SMSIncluded),
			MonthlySantim: p.MonthlyETB * santim,
			AnnualSantim:  model.PeriodPrice(p.MonthlyETB, model.CycleAnnual) * santim,
		})
	}
	return out
}

// frame is what billing, alerts and support say in the dashboard's frame.
func frame(cfg *config.Config, svc *service.Services, inbox *alertsapp.Inbox) identityhttp.Frame {
	return identityhttp.Frame{
		Standing: func(p *identity.Principal) *api.Standing {
			return web.Standing(service.StandingOf(p, time.Now()), p.CanManageCompany())
		},
		Alerts: func(ctx context.Context, p *identity.Principal) (int, error) {
			return inbox.Unread(ctx, p.TenantID, p.UserID)
		},
		Questions: func(ctx context.Context) (int, error) {
			n, err := svc.Support.Waiting(ctx)
			return int(n), err
		},
		Simulated: simulated(cfg, svc.Billing.Providers()),
		Zone:      cfg.Timezone,
	}
}

// simulated is what only pretends to work on this server.
func simulated(cfg *config.Config, pays []payments.Provider) []string {
	var out []string
	if cfg.SMS.Provider == config.Mock {
		out = append(out, "sms")
	}
	if cfg.Mail.Provider == config.Mock {
		out = append(out, "email")
	}
	if slices.ContainsFunc(pays, payments.Provider.Mock) {
		out = append(out, "payments")
	}
	return out
}
