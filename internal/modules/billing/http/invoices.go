package http

import (
	"context"
	"net/url"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/payments"
)

// GetInvoice is one of the company's invoices and, while it is open, how to pay it.
func (h *Handler) GetInvoice(
	ctx context.Context, r api.GetInvoiceRequestObject,
) (api.GetInvoiceResponseObject, error) {
	d, err := h.Invoices.Get(ctx, identity.ActorFrom(ctx), r.Id)
	if err != nil {
		return nil, err
	}
	out := h.invoiceJSON(d)
	if d.Status == domain.InvoiceOpen {
		out.Pay = h.waysToPay(d.Invoice, identity.PrincipalFrom(ctx))
	}
	return api.GetInvoice200JSONResponse(out), nil
}

func (h *Handler) invoiceJSON(d app.Detail) api.Invoice {
	i, sum := d.Invoice, summaryJSON(d.Invoice, h.Now())
	out := api.Invoice{
		Id: sum.Id, Number: sum.Number, Kind: sum.Kind, Status: sum.Status, IssuedAt: sum.IssuedAt, DueAt: sum.DueAt,
		PaidAt: sum.PaidAt, CancelledAt: apihttp.UTC(i.VoidedAt), Lapses: sum.Lapses,
		PeriodStart: apihttp.UTC(i.PeriodStart), PeriodEnd: apihttp.UTC(i.PeriodEnd),
		Plan: planNamed(i.Plan), Cycle: apihttp.Code(text.KindCycle, i.Cycle),
		BilledTo:       api.BilledTo{Name: i.BilledTo.Name, Tin: i.BilledTo.TIN, City: i.BilledTo.City},
		SubtotalSantim: int(i.Subtotal), VatPercent: domain.VATPercent, VatSantim: int(i.VAT),
		TotalSantim: sum.TotalSantim,
		Lines:       make([]api.InvoiceLine, len(i.Lines)), Payments: make([]api.InvoicePayment, len(d.Payments)),
		SupportEmail: h.SupportEmail,
	}
	for n, l := range i.Lines {
		out.Lines[n] = api.InvoiceLine{
			Description: l.Description, Quantity: int(l.Quantity), UnitSantim: int(l.Unit), AmountSantim: int(l.Amount),
		}
	}
	if t := i.Texts; t != nil {
		out.Texts = &api.InvoiceTexts{
			Month: t.Month, Sent: int(t.Sent), Included: int(t.Included), Charged: int(t.Extra),
		}
	}
	for n, p := range d.Payments {
		out.Payments[n] = api.InvoicePayment{
			Id: p.ID, Provider: h.providerJSON(p.Provider), Status: apihttp.Code(text.KindPayment, p.Status),
			AmountSantim: int(p.Amount), At: p.CreatedAt.UTC(), Reference: p.Reference, Note: p.Note,
			RefundDue: p.RefundDue,
		}
		if p.Payer != nil {
			out.Payments[n].PayerPhone = new(phone.Mask(*p.Payer))
		}
	}
	return out
}

// waysToPay is how someone can pay an open invoice.
func (h *Handler) waysToPay(i domain.Invoice, payer *identity.Principal) *api.InvoiceWays {
	out := &api.InvoiceWays{
		ConfirmEmail: !payer.EmailVerified, Checkouts: []api.CodeLabel{}, ByPhone: []api.PayByPhone{},
		BankDetails: orNull(h.BankDetails), Simulated: h.simulated(),
	}
	for _, p := range h.Providers {
		switch way := p.(type) {
		case payments.Starter:
			out.Checkouts = append(out.Checkouts, h.providerJSON(p.Code()))
		case payments.Referenced:
			reference := domain.PayReference(i.Number)
			out.ByPhone = append(out.ByPhone, api.PayByPhone{
				Provider: h.providerJSON(p.Code()), MerchantId: way.MerchantID(), Reference: reference,
				SimulatorUrl: orNull(h.simulatorOf(way, reference, payer.Phone)),
			})
		}
	}
	return out
}

// simulatorOf is the page that plays a payer's phone; "" where a real one is needed.
func (h *Handler) simulatorOf(p payments.Referenced, reference, phone string) string {
	ask := url.Values{"merchant": {p.MerchantID()}, "ref": {reference}}.Encode()
	switch {
	case p.Mock():
		return "/dev/" + p.Code() + "?" + ask
	case h.Sandbox != "":
		if phone == "" {
			phone = somePhone
		}
		return h.Sandbox + "/phones/" + url.PathEscape(phone) + "?" + ask
	default:
		return ""
	}
}

// PayInvoice starts a payment, which the payer finishes at the provider's page.
func (h *Handler) PayInvoice(
	ctx context.Context, r api.PayInvoiceRequestObject,
) (api.PayInvoiceResponseObject, error) {
	who := identity.PrincipalFrom(ctx)
	started, err := h.Invoices.Pay(ctx, app.Payer{
		Actor: identity.ActorFrom(ctx), Company: who.TenantName, EmailConfirmed: who.EmailVerified,
	}, r.Id, r.Body.Provider)
	if err != nil {
		return nil, err
	}
	return api.PayInvoice201JSONResponse{PaymentId: started.Payment, CheckoutUrl: started.Page}, nil
}

// GetPayment is how a payment went, or that it waits.
func (h *Handler) GetPayment(
	ctx context.Context, r api.GetPaymentRequestObject,
) (api.GetPaymentResponseObject, error) {
	p, err := h.Payments.Payment(ctx, identity.ActorFrom(ctx), r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPayment200JSONResponse{
		Id: p.ID, Invoice: api.PaymentInvoice{Id: p.InvoiceID, Number: p.InvoiceNumber},
		Provider: h.providerJSON(p.Provider), Status: apihttp.Code(text.KindPayment, p.Status),
		AmountSantim: int(p.Amount), At: p.CreatedAt.UTC(), Note: p.Note, RefundDue: p.RefundDue,
		Simulated: h.simulated(),
	}, nil
}
