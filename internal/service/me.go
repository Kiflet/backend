package service

import (
	"github.com/kiflet/backend/internal/model"
)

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
