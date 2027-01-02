package http

import (
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// StandingJSON is a company's standing as the API sends it. Only someone who can put it
// right is told how.
func StandingJSON(s domain.Standing, canManage bool) api.Standing {
	out := api.Standing{
		State: string(s.State), ReadOnly: s.ReadOnly(), DaysLeft: s.DaysLeft,
		TrialEndsAt: apihttp.UTC(s.TrialEnds), EndsAt: apihttp.UTC(s.Ends), ReadOnlyAt: apihttp.UTC(s.ReadOnlyAt),
	}
	if s.Debt != nil {
		out.Invoice = &api.StandingInvoice{Number: s.Debt.Number, DueAt: s.Debt.DueAt.UTC()}
	}
	if a := s.Action(); a != "" && canManage {
		out.Action = &a
	}
	return out
}

// summaryJSON is an invoice as a list shows it.
func summaryJSON(i domain.Invoice, now time.Time) api.InvoiceSummary {
	return api.InvoiceSummary{
		Id: i.ID, Number: i.Number, Kind: apihttp.Code(text.KindInvoiceKind, i.Kind),
		Status: apihttp.Code(text.KindInvoice, i.State(now)), IssuedAt: i.IssuedAt.UTC(), DueAt: i.DueAt.UTC(),
		PaidAt: apihttp.UTC(i.PaidAt), TotalSantim: int(i.Total), Lapses: i.Lapses(),
	}
}

// summariesJSON are invoices as a list shows them.
func summariesJSON(list []domain.Invoice, now time.Time) []api.InvoiceSummary {
	out := make([]api.InvoiceSummary, len(list))
	for i, one := range list {
		out[i] = summaryJSON(one, now)
	}
	return out
}

// planNamed is a plan's code with its name.
func planNamed(code string) api.CodeLabel {
	return api.CodeLabel{Code: code, Label: domain.PlanName(code)}
}

// companyJSON names a company, or one that was deleted, which has no ID.
func companyJSON(id *uuid.UUID, name string) api.CompanyRef {
	return api.CompanyRef{Id: id, Name: name}
}

// orNull is a setting or a word that there may be none of.
func orNull[T ~string](v T) *string {
	if v == "" {
		return nil
	}
	return new(string(v))
}

func santim(v int64) *int { return new(int(v)) }

func (h *Handler) providerJSON(code string) api.CodeLabel {
	return api.CodeLabel{Code: code, Label: h.Providers.Label(code)}
}
