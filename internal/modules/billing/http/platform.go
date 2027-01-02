package http

import (
	"context"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// GetPlatformBilling is what the companies pay and owe.
func (h *Handler) GetPlatformBilling(
	ctx context.Context, _ api.GetPlatformBillingRequestObject,
) (api.GetPlatformBillingResponseObject, error) {
	m, err := h.Operator.Money(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := api.GetPlatformBilling200JSONResponse{
		RecurringSantim: int(m.Recurring), Paying: m.Paying, CollectedSantim: int(m.Collected),
		UnpaidSantim: int(m.Owed), Overdue: m.Overdue, Unpaid: make([]api.PlatformInvoiceRow, len(m.Unpaid)),
		Refunds: h.paymentsJSON(m.Refunds), Payments: h.paymentsJSON(m.Payments),
	}
	now := h.Now()
	for n, i := range m.Unpaid {
		out.Unpaid[n] = api.PlatformInvoiceRow{
			Company: companyJSON(i.Company, i.CompanyName), Plan: planNamed(i.Plan), Invoice: summaryJSON(i, now),
		}
	}
	return out, nil
}

func (h *Handler) paymentsJSON(list []domain.Payment) []api.PlatformPayment {
	out := make([]api.PlatformPayment, len(list))
	for n, p := range list {
		at := p.CreatedAt
		if p.CompletedAt != nil {
			at = *p.CompletedAt
		}
		out[n] = api.PlatformPayment{
			Id: p.ID, Company: companyJSON(p.Company, p.CompanyName),
			Invoice:  api.PaymentInvoice{Id: p.InvoiceID, Number: p.InvoiceNumber},
			Provider: h.providerJSON(p.Provider), Status: apihttp.Code(text.KindPayment, p.Status),
			AmountSantim: int(p.Amount), At: at.UTC(), Reference: p.Reference, PayerPhone: p.Payer,
			Note: p.Note, RefundDue: p.RefundDue,
		}
	}
	return out
}

// GetPlatformInvoice is any company's invoice, as the operator manages it.
func (h *Handler) GetPlatformInvoice(
	ctx context.Context, r api.GetPlatformInvoiceRequestObject,
) (api.GetPlatformInvoiceResponseObject, error) {
	out, err := h.platformInvoice(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPlatformInvoice200JSONResponse(out), nil
}

func (h *Handler) platformInvoice(ctx context.Context, id uuid.UUID) (api.PlatformInvoice, error) {
	d, err := h.Operator.Invoice(ctx, identity.ActorFrom(ctx), id)
	if err != nil {
		return api.PlatformInvoice{}, err
	}
	out := api.PlatformInvoice{
		Company: companyJSON(d.Company, d.CompanyName), Invoice: h.invoiceJSON(d), Actions: []string{},
	}
	if d.Status == domain.InvoiceOpen {
		out.Actions = append(out.Actions, "mark_paid", "cancel")
	}
	return out, nil
}

// MarkInvoicePaid records a bank transfer that arrived.
func (h *Handler) MarkInvoicePaid(
	ctx context.Context, r api.MarkInvoicePaidRequestObject,
) (api.MarkInvoicePaidResponseObject, error) {
	note := database.OrZero(r.Body.Note)
	if err := h.Operator.MarkPaid(ctx, identity.ActorFrom(ctx), r.Id, r.Body.Reference, note); err != nil {
		return nil, err
	}
	out, err := h.platformInvoice(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.MarkInvoicePaid200JSONResponse(out), nil
}

// CancelInvoice cancels an unpaid invoice.
func (h *Handler) CancelInvoice(
	ctx context.Context, r api.CancelInvoiceRequestObject,
) (api.CancelInvoiceResponseObject, error) {
	err := h.Operator.CancelInvoice(ctx, identity.ActorFrom(ctx), r.Id, database.OrZero(r.Body.Reason))
	if err != nil {
		return nil, err
	}
	out, err := h.platformInvoice(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.CancelInvoice200JSONResponse(out), nil
}

// MarkPaymentRefunded records that money which wasn't owed was sent back.
func (h *Handler) MarkPaymentRefunded(
	ctx context.Context, r api.MarkPaymentRefundedRequestObject,
) (api.MarkPaymentRefundedResponseObject, error) {
	if err := h.Operator.MarkRefunded(ctx, identity.ActorFrom(ctx), r.Id, r.Body.Reference); err != nil {
		return nil, err
	}
	return api.MarkPaymentRefunded200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
