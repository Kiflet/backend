package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// The operations of a company's billing, its invoices and its payments,
// for Kiflet/web (docs/migration.md, phase 4, wave 7).

func (s *Server) mountBillingAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany, s.requireAPIRole((*service.Principal).CanManageCompany))
		r.Get("/billing", s.apiBilling)
		r.Post("/billing/plan", s.apiChoosePlan)
		r.Post("/billing/cancel", s.apiStopRenewal)
		r.Post("/billing/resume", s.apiResumeRenewal)
		r.Get("/invoices/{id}", s.apiInvoice)
		r.Post("/invoices/{id}/pay", asStaff(s.replays.Once(s.apiPayInvoice)))
		r.Get("/payments/{id}", s.apiPayment)
	})
}

func planCode(code string) api.CodeLabel {
	return api.CodeLabel{Code: code, Label: model.PlanName(code)}
}

func (s *Server) providerCode(code string) api.CodeLabel {
	return api.CodeLabel{Code: code, Label: s.svc.Billing.ProviderLabel(code)}
}

// textOrNil is a setting that may be empty.
func textOrNil(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (s *Server) apiBilling(w http.ResponseWriter, r *http.Request) {
	o, err := s.svc.Billing.Overview(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	u, err := s.svc.Tenants.Usage(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	t, now := o.Tenant, time.Now()
	out := api.Billing{
		Standing: *Standing(o.Standing, true), Renews: o.Subscribed && !o.Ending,
		Plan:      api.BillingPlan{Code: t.Plan, Label: model.PlanName(t.Plan), Drivers: int(t.MaxDrivers), Texts: int(t.SmsQuota), PeriodStart: apihttp.UTC(t.PeriodStart), PeriodEnd: apihttp.UTC(t.PeriodEnd)},
		ThisMonth: api.BillingMonth{Booked: int(u.ShipmentsThisMonth), Delivered: int(u.DeliveredThisMonth), Vehicles: int(u.Vehicles), Staff: int(u.Staff)},
		Drivers:   api.Allowance{Used: int(u.ActiveDrivers), Allowed: int(u.MaxDrivers)}, Texts: api.Allowance{Used: int(u.SMSThisMonth), Allowed: int(u.SMSIncluded)},
		ToPay: make([]api.InvoiceSummary, len(o.Open)), Invoices: make([]api.InvoiceSummary, len(o.Invoices)), Plans: make([]api.PlanOffer, len(o.Options)),
		BilledTo:  api.BilledTo{Name: t.Name, Tin: t.Tin, City: &t.RegionCity, Email: t.ContactEmail},
		WaysToPay: []api.CodeLabel{}, BankDetails: textOrNil(s.cfg.Payments.BankDetails), VatPercent: model.VATPercent, ExtraTextSantim: model.SMSOverageSantim, Actions: []string{},
	}
	if t.Plan != model.PlanTrial {
		cycle, price := officeCode(text.KindCycle, t.BillingCycle), int(o.Current.Monthly)
		if t.BillingCycle == model.CycleAnnual {
			price = int(o.Current.Annual)
		}
		out.Plan.Cycle = &cycle
		if o.Current.Offered { // not once it has ended
			out.Plan.PriceSantim = &price
		}
	}
	if o.Subscribed && !o.Ending && (t.PendingPlan != nil || t.PendingCycle != nil) {
		out.NextPeriod = &api.BillingNext{From: database.OrZero(t.PeriodEnd).UTC()}
		if t.PendingPlan != nil {
			p := planCode(*t.PendingPlan)
			out.NextPeriod.Plan = &p
		}
		if t.PendingCycle != nil {
			c := officeCode(text.KindCycle, *t.PendingCycle)
			out.NextPeriod.Cycle = &c
		}
	}
	switch {
	case o.Ending:
		out.Actions = append(out.Actions, "resume_renewal")
	case o.Subscribed:
		out.Actions = append(out.Actions, "stop_renewal")
	}
	for i, inv := range o.Open {
		out.ToPay[i] = invoiceSummary(inv, now)
	}
	for i, inv := range o.Invoices {
		out.Invoices[i] = invoiceSummary(inv, now)
	}
	for i, p := range o.Options {
		out.Plans[i] = planOffer(p)
	}
	for _, p := range s.svc.Billing.Providers() {
		out.WaysToPay = append(out.WaysToPay, s.providerCode(p.Code()))
	}
	writeJSON(w, http.StatusOK, out)
}

func planOffer(p service.PlanOption) api.PlanOffer {
	out := api.PlanOffer{
		Code: p.Code, Label: p.Name, Drivers: int(p.MaxDrivers), Texts: int(p.SMSIncluded), Current: p.Current, Next: p.Pending,
		Change: textOrNil(p.Change), Blocked: textOrNil(p.Blocked),
	}
	if p.Offered {
		monthly, annual := int(p.Monthly), int(p.Annual)
		out.MonthlySantim, out.AnnualSantim = &monthly, &annual
	}
	return out
}

func invoiceSummary(inv db.Invoice, now time.Time) api.InvoiceSummary {
	return api.InvoiceSummary{
		Id: inv.ID, Number: inv.Number, Kind: officeCode(text.KindInvoiceKind, inv.Kind), Status: officeCode(text.KindInvoice, service.InvoiceState(inv.Status, inv.DueAt, now)),
		IssuedAt: inv.IssuedAt.UTC(), DueAt: inv.DueAt.UTC(), PaidAt: apihttp.UTC(inv.PaidAt), TotalSantim: int(inv.TotalSantim), Lapses: service.Lapses(inv.Kind),
	}
}

func (s *Server) apiChoosePlan(w http.ResponseWriter, r *http.Request) {
	var in api.PlanChoice
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	change, err := s.svc.Billing.ChoosePlan(r.Context(), principal(r), in.Plan, in.Cycle, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.BillingChange{Message: textOrNil(change.Message)}
	if change.Invoice != nil {
		inv := invoiceSummary(*change.Invoice, time.Now())
		out.Invoice = &inv
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) billingChanged(w http.ResponseWriter, r *http.Request, message string, err error) {
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.BillingChange{Message: &message})
}

func (s *Server) apiStopRenewal(w http.ResponseWriter, r *http.Request) {
	msg, err := s.svc.Billing.CancelRenewal(r.Context(), principal(r), clientInfo(r))
	s.billingChanged(w, r, msg, err)
}

func (s *Server) apiResumeRenewal(w http.ResponseWriter, r *http.Request) {
	msg, err := s.svc.Billing.ResumeRenewal(r.Context(), principal(r), clientInfo(r))
	s.billingChanged(w, r, msg, err)
}

func (s *Server) apiInvoice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	d, err := s.svc.Billing.Invoice(r.Context(), principal(r), id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := s.invoiceJSON(d)
	if d.Invoice.Status == "open" {
		out.Pay = s.invoiceWays(r, d)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) invoiceJSON(d *service.InvoiceDetail) api.Invoice {
	inv := d.Invoice
	sum := invoiceSummary(inv, time.Now())
	out := api.Invoice{
		Id: sum.Id, Number: sum.Number, Kind: sum.Kind, Status: sum.Status, IssuedAt: sum.IssuedAt, DueAt: sum.DueAt, PaidAt: sum.PaidAt, TotalSantim: sum.TotalSantim, Lapses: sum.Lapses,
		CancelledAt: apihttp.UTC(inv.VoidedAt), PeriodStart: apihttp.UTC(inv.PeriodStart), PeriodEnd: apihttp.UTC(inv.PeriodEnd), Plan: planCode(inv.Plan), Cycle: officeCode(text.KindCycle, inv.BillingCycle),
		BilledTo: api.BilledTo{Name: inv.CustomerName, Tin: inv.CustomerTin, City: inv.CustomerCity}, SubtotalSantim: int(inv.SubtotalSantim), VatPercent: model.VATPercent, VatSantim: int(inv.VatSantim),
		Lines: make([]api.InvoiceLine, len(d.Lines)), Payments: make([]api.InvoicePayment, len(d.Payments)), SupportEmail: s.cfg.Support.Email,
	}
	for i, l := range d.Lines {
		out.Lines[i] = api.InvoiceLine{Description: l.Description, Quantity: int(l.Quantity), UnitSantim: int(l.Unit), AmountSantim: int(l.Amount)}
	}
	if u := d.Usage; u != nil {
		out.Texts = &api.InvoiceTexts{Month: u.Month, Sent: int(u.Sent), Included: int(u.Included), Charged: int(u.Extra)}
	}
	for i, p := range d.Payments {
		out.Payments[i] = api.InvoicePayment{
			Id: p.ID, Provider: s.providerCode(p.Provider), Status: officeCode(text.KindPayment, p.Status), AmountSantim: int(p.AmountSantim),
			At: p.CreatedAt.UTC(), Reference: p.Reference, Note: p.Note, RefundDue: p.RefundDue,
		}
		if p.PayerPhone != nil {
			masked := phone.Mask(*p.PayerPhone)
			out.Payments[i].PayerPhone = &masked
		}
	}
	return out
}

// invoiceWays is how the person signed in can pay an open invoice.
func (s *Server) invoiceWays(r *http.Request, d *service.InvoiceDetail) *api.InvoiceWays {
	out := &api.InvoiceWays{
		ConfirmEmail: !principal(r).EmailVerified, Checkouts: []api.CodeLabel{}, ByPhone: []api.PayByPhone{},
		BankDetails: textOrNil(s.cfg.Payments.BankDetails), Simulated: s.paymentsSimulated(),
	}
	for _, o := range s.payOptions(r, d) {
		if o.Checkout {
			out.Checkouts = append(out.Checkouts, s.providerCode(o.Code))
			continue
		}
		out.ByPhone = append(out.ByPhone, api.PayByPhone{Provider: s.providerCode(o.Code), MerchantId: o.MerchantID, Reference: d.PayReference(), SimulatorUrl: textOrNil(o.Simulated)})
	}
	return out
}

// paymentsSimulated is whether no money moves on this server.
func (s *Server) paymentsSimulated() bool { return s.mockPay || s.cfg.SandboxURL != "" }

func (s *Server) apiPayInvoice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.InvoicePay
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	pay, checkout, err := s.svc.Billing.Pay(r.Context(), principal(r), id, in.Provider, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.PaymentStarted{PaymentId: pay.ID, CheckoutUrl: checkout})
}

func (s *Server) apiPayment(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.svc.Billing.CheckPayment(r.Context(), principal(r), id)
	p, err := s.svc.Billing.Payment(r.Context(), principal(r), id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.PaymentDetail{
		Id: p.ID, Invoice: api.PaymentInvoice{Id: p.InvoiceID, Number: p.InvoiceNumber}, Provider: s.providerCode(p.Provider), Status: officeCode(text.KindPayment, p.Status),
		AmountSantim: int(p.AmountSantim), At: p.CreatedAt.UTC(), Note: p.Note, RefundDue: p.RefundDue, Simulated: s.paymentsSimulated(),
	})
}

// payOption is a way to pay an invoice, as its page offers it.
type payOption struct {
	Code, Label string
	// Checkout providers take the payer to their page.
	Checkout bool
	// Otherwise the payer pays MerchantID from their phone, quoting the
	// invoice's reference.
	MerchantID string
	// Simulated is the page that plays the payer's side, when it is played.
	Simulated string
}

func (s *Server) payOptions(r *http.Request, d *service.InvoiceDetail) []payOption {
	var out []payOption
	for _, p := range s.svc.Billing.Providers() {
		o := payOption{Code: p.Code(), Label: p.Label()}
		switch prov := p.(type) {
		case payments.Starter:
			o.Checkout = true
		case payments.Referenced:
			o.MerchantID = prov.MerchantID()
			ref := url.Values{"merchant": {o.MerchantID}, "ref": {d.PayReference()}}
			switch {
			case p.Mock():
				o.Simulated = "/dev/" + p.Code() + "?" + ref.Encode()
			case s.cfg.SandboxURL != "":
				msisdn := "0911000000"
				if me := principal(r); me != nil && me.Phone != "" {
					msisdn = me.Phone
				}
				o.Simulated = s.cfg.SandboxURL + "/phones/" + url.PathEscape(msisdn) + "?" + ref.Encode()
			}
		default:
			continue
		}
		out = append(out, o)
	}
	return out
}

// paymentFail answers a payment provider's call that failed: one that isn't
// signed or logged in gets 401, one that can't be read 400, and billing's
// refusals their usual status.
func (s *Server) paymentFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, payments.ErrBadSignature), errors.Is(err, payments.ErrUnauthorized):
		s.log.WarnContext(r.Context(), "payment provider call refused",
			logger.Err(err), slog.String("path", r.RequestURI))
		writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "The call could not be verified.")
	case errors.Is(err, payments.ErrMalformed):
		writeJSONError(w, r, http.StatusBadRequest, "validation_error", "The call could not be read.")
	default:
		s.apiError(w, r, err)
	}
}
