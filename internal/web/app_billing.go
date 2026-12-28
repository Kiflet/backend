package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/service"
)

// ---------------------------------------------------------------------------
// A company's billing (FR-043 to FR-045)
// ---------------------------------------------------------------------------

func (s *Server) billingPage(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	o, err := s.svc.Billing.Overview(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	usage, err := s.svc.Tenants.Usage(r.Context(), p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Billing", "billing", map[string]any{"O": o, "Usage": usage, "VAT": model.VATPercent})
	v.Form = url.Values{"cycle": {o.Tenant.BillingCycle}}
	if o.Tenant.PendingCycle != nil {
		v.Form.Set("cycle", *o.Tenant.PendingCycle)
	}
	s.render(w, r, http.StatusOK, "app/billing", v)
}

func (s *Server) billingChoose(w http.ResponseWriter, r *http.Request) {
	change, err := s.svc.Billing.ChoosePlan(r.Context(), principal(r), r.PostFormValue("plan"), r.PostFormValue("cycle"), clientInfo(r))
	if err != nil {
		s.actionResult(w, r, "/app/billing", err, "")
		return
	}
	if change.Invoice != nil {
		s.setFlash(w, "success", "Invoice "+change.Invoice.Number+" is ready. The new plan applies as soon as it is paid.")
		http.Redirect(w, r, "/app/billing/invoices/"+change.Invoice.ID.String(), http.StatusSeeOther)
		return
	}
	s.back(w, r, "/app/billing", "success", change.Message)
}

func (s *Server) billingCancel(w http.ResponseWriter, r *http.Request) {
	msg, err := s.svc.Billing.CancelRenewal(r.Context(), principal(r), clientInfo(r))
	s.actionResult(w, r, "/app/billing", err, msg)
}

func (s *Server) billingResume(w http.ResponseWriter, r *http.Request) {
	msg, err := s.svc.Billing.ResumeRenewal(r.Context(), principal(r), clientInfo(r))
	s.actionResult(w, r, "/app/billing", err, msg)
}

func (s *Server) invoicePage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	d, err := s.svc.Billing.Invoice(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderInvoice(w, r, d, false)
}

func (s *Server) renderInvoice(w http.ResponseWriter, r *http.Request, d *service.InvoiceDetail, platform bool) {
	nav := "billing"
	if platform {
		nav = "platform-billing"
	}
	labels := map[string]string{}
	for _, pay := range d.Payments {
		labels[pay.Provider] = s.svc.Billing.ProviderLabel(pay.Provider)
	}
	v := s.view(w, r, "Invoice "+d.Invoice.Number, nav, map[string]any{
		"D": d, "Platform": platform, "Options": s.payOptions(r, d), "Labels": labels,
		"Sandbox": s.cfg.SandboxURL, "VAT": model.VATPercent,
	})
	s.render(w, r, http.StatusOK, "app/invoice", v)
}

func (s *Server) invoicePay(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	_, checkout, err := s.svc.Billing.Pay(r.Context(), principal(r), id, r.PostFormValue("provider"), clientInfo(r))
	if err != nil {
		s.actionResult(w, r, "/app/billing/invoices/"+id.String(), err, "")
		return
	}
	// To the provider's checkout, which sends the payer back to the payment
	// page. The CSP's form-action lets this redirect through.
	http.Redirect(w, r, checkout, http.StatusSeeOther)
}

// paymentPage is where the provider's checkout sends the payer back to. It
// reloads itself until the provider reports how the payment went, and asks
// the provider in case its report is lost.
func (s *Server) paymentPage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	s.svc.Billing.CheckPayment(r.Context(), principal(r), id)
	pay, err := s.svc.Billing.Payment(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Payment", "billing", map[string]any{"Pay": pay, "Label": s.svc.Billing.ProviderLabel(pay.Provider)})
	s.render(w, r, http.StatusOK, "app/payment", v)
}

// ---------------------------------------------------------------------------
// Payment providers
// ---------------------------------------------------------------------------

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	return r.body.Write(b)
}

func (r *recorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
}

// ---------------------------------------------------------------------------
// The platform operator
// ---------------------------------------------------------------------------

func (s *Server) platformBilling(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Billing.Platform(r.Context(), principal(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "app/platform_billing", s.view(w, r, "Billing", "platform-billing", b))
}

func (s *Server) platformInvoice(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	d, err := s.svc.Billing.PlatformInvoice(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderInvoice(w, r, d, true)
}

func (s *Server) platformMarkPaid(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	err = s.svc.Billing.MarkPaid(r.Context(), principal(r), id, r.PostFormValue("reference"), r.PostFormValue("note"), clientInfo(r))
	s.actionResult(w, r, "/app/platform/billing", err, "Payment recorded. The company has its receipt.")
}

func (s *Server) platformVoid(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	err = s.svc.Billing.VoidInvoice(r.Context(), principal(r), id, r.PostFormValue("reason"), clientInfo(r))
	s.actionResult(w, r, "/app/platform/billing", err, "Invoice cancelled.")
}

func (s *Server) platformRefunded(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	err = s.svc.Billing.MarkRefunded(r.Context(), principal(r), id, r.PostFormValue("reference"), clientInfo(r))
	s.actionResult(w, r, "/app/platform/billing", err, "Refund recorded. The company has been told.")
}

func (s *Server) platformExtendTrial(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	days, _ := strconv.Atoi(r.PostFormValue("days"))
	err = s.svc.Billing.ExtendTrial(r.Context(), principal(r), id, days, clientInfo(r))
	s.actionResult(w, r, "/app/platform", err, "Trial extended. The company has been told.")
}

func (s *Server) platformOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	// An empty price withdraws the offer.
	raw := strings.ReplaceAll(strings.TrimSpace(r.PostFormValue("price")), ",", "")
	var price int64
	if raw != "" {
		if price, err = strconv.ParseInt(raw, 10, 64); err != nil {
			s.actionResult(w, r, "/app/platform", &service.Error{Kind: service.KindInvalid, Message: "Enter the monthly price in whole birr."}, "")
			return
		}
	}
	drivers, _ := strconv.Atoi(r.PostFormValue("max_drivers"))
	texts, _ := strconv.Atoi(r.PostFormValue("sms_quota"))
	err = s.svc.Billing.SetEnterpriseOffer(r.Context(), principal(r), id, price, drivers, texts, clientInfo(r))
	msg := "Enterprise terms saved and sent to the company."
	if price == 0 {
		msg = "Enterprise offer withdrawn."
	}
	s.actionResult(w, r, "/app/platform", err, msg)
}
