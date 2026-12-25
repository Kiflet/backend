package service

import (
	"github.com/kiflet/backend/internal/model"
)

// Pages of the dashboard, as GET /me names them. The web app has a page for
// each; which ones a person sees is decided here.
const (
	PageOverview  = "overview"
	PageShipments = "shipments"
	PageDrivers   = "drivers"
	PageVehicles  = "vehicles"
	PageAlerts    = "alerts"
	PageReports   = "reports"
	PageTeam      = "team"
	PageBilling   = "billing"
	PageSettings  = "settings"
	PageHelp      = "help"
	PageCompanies = "companies"
	PageSupport   = "support"
	PageAudit     = "audit"
	PageHealth    = "health"
)

// NavSection is a group of pages in the dashboard's navigation.
type NavSection struct {
	Section string // "dispatch", "company", "help" or "operator"
	Pages   []string
}

// NavigationOf is the pages a person sees, in order. Someone who must
// choose a password sees none until they have.
func NavigationOf(p *Principal) []NavSection {
	switch {
	case p.MustChangeCredential || p.IsDriver():
		return nil
	case p.IsPlatformAdmin():
		return []NavSection{{"operator", []string{PageCompanies, PageBilling, PageSupport, PageAudit, PageHealth}}}
	}
	nav := []NavSection{{"dispatch", []string{PageOverview, PageShipments, PageDrivers, PageVehicles, PageAlerts, PageReports}}}
	if p.CanManageCompany() {
		nav = append(nav, NavSection{"company", []string{PageTeam, PageBilling, PageSettings}})
	}
	return append(nav, NavSection{"help", []string{PageHelp}})
}

// What the standing banner offers someone who can manage the company
// (Standing.Action).
const (
	StandingChoosePlan = "choose_plan"
	StandingPay        = "pay"
	StandingResume     = "resume_renewal"
)

// Action is what puts the company's standing right, or "" when nothing
// needs doing.
func (s Standing) Action() string {
	switch s.State {
	case StandingTrialing, StandingTrialEnded, StandingEnded:
		return StandingChoosePlan
	case StandingDue, StandingPastDue, StandingReadOnly:
		return StandingPay
	case StandingActive:
		if !s.Ends.IsZero() {
			return StandingResume
		}
	}
	return ""
}

// SignupPlans are what a company can choose as it signs up: the free
// trial, and the plans it can pay for by itself.
func SignupPlans() []model.Plan {
	var out []model.Plan
	for _, p := range model.Plans {
		if p.SelfServe || p.Code == model.PlanTrial {
			out = append(out, p)
		}
	}
	return out
}
