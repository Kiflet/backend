//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
)

const billingPath = "/api/v1/billing"

func (b *browser) billing() (out api.Billing) {
	b.e.t.Helper()
	b.call(http.StatusOK, "GET", billingPath, nil, &out)
	return out
}

// offer is one of the plans a billing page offers.
func offer(t *testing.T, bill api.Billing, code string) api.PlanOffer {
	t.Helper()
	i := slices.IndexFunc(bill.Plans, func(p api.PlanOffer) bool { return p.Code == code })
	if i < 0 {
		t.Fatalf("no %s plan in %+v", code, bill.Plans)
	}
	return bill.Plans[i]
}

// TestBillingAPI (FR-043, FR-044): a company on its trial chooses a plan
// and pays its invoice through the API, at a provider's checkout.
func TestBillingAPI(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Billing API"), e.company("Other Billing API")

	bill := office.billing()
	if bill.Standing.State != "trialing" || bill.Plan.Cycle != nil || bill.Plan.PriceSantim != nil || bill.Renews || len(bill.Invoices) != 0 || len(bill.WaysToPay) != 2 || bill.VatPercent != 15 || len(bill.Actions) != 0 {
		t.Errorf("on a trial: %+v", bill)
	}
	if p := offer(t, bill, "business"); p.MonthlySantim == nil || *p.MonthlySantim != 900000 || orEmpty(p.Change) != "subscribe" || p.Blocked != nil {
		t.Errorf("the business plan: %+v", p)
	}
	if p := offer(t, bill, "enterprise"); p.MonthlySantim != nil || p.Change != nil {
		t.Errorf("enterprise, with no offer: %+v", p)
	}

	office.refused("a cycle there isn't", http.StatusBadRequest, "validation_error", "POST", billingPath+"/plan", nil, map[string]any{"plan": "business", "cycle": "weekly"})
	var change api.BillingChange
	office.call(http.StatusOK, "POST", billingPath+"/plan", map[string]any{"plan": "business", "cycle": "monthly"}, &change)
	if change.Invoice == nil || change.Message != nil || change.Invoice.TotalSantim != 1035000 || change.Invoice.Kind.Label != "First period" || change.Invoice.Status.Code != "open" || !change.Invoice.Lapses {
		t.Fatalf("choosing a plan: %+v", change)
	}
	invoice := "/api/v1/invoices/" + change.Invoice.Id.String()
	if bill := office.billing(); len(bill.ToPay) != 1 || bill.ToPay[0].Id != change.Invoice.Id || len(bill.Invoices) != 1 {
		t.Errorf("to pay: %+v", bill.ToPay)
	}

	read := func() (out api.Invoice) {
		t.Helper()
		office.call(http.StatusOK, "GET", invoice, nil, &out)
		return out
	}
	inv := read()
	if inv.SubtotalSantim != 900000 || inv.VatSantim != 135000 || len(inv.Lines) != 1 || inv.Lines[0].AmountSantim != 900000 || inv.BilledTo.Name != "Billing API" || inv.Plan.Label != "Business" || inv.Texts != nil || inv.SupportEmail == "" {
		t.Errorf("the invoice: %+v", inv)
	}
	if p := inv.Pay; p == nil || !p.ConfirmEmail || !p.Simulated || len(p.Checkouts) != 1 || p.Checkouts[0].Code != "telebirr" || len(p.ByPhone) != 1 || p.ByPhone[0].Reference == "" || p.ByPhone[0].SimulatorUrl == nil {
		t.Fatalf("the ways to pay: %+v", p)
	}
	office.refused("before the email is confirmed", http.StatusForbidden, "forbidden", "POST", invoice+"/pay", nil, map[string]any{"provider": "telebirr"})
	office.confirmEmail()
	office.refused("CBE Birr, paid from a phone", http.StatusBadRequest, "validation_error", "POST", invoice+"/pay", nil, map[string]any{"provider": "cbebirr"})

	// The payer declines, then pays.
	pay := func(answer string) (out api.PaymentDetail) {
		t.Helper()
		key, start := newKey(), api.PaymentStarted{}
		if status, _ := office.api("POST", invoice+"/pay", key, map[string]any{"provider": "telebirr"}, &start); status != http.StatusCreated {
			t.Fatalf("starting to pay: %d", status)
		}
		var again api.PaymentStarted
		if _, h := office.api("POST", invoice+"/pay", key, map[string]any{"provider": "telebirr"}, &again); h.Get("Idempotent-Replayed") != "true" || again != start {
			t.Errorf("a replay started another payment: %+v", again)
		}
		path := "/api/v1/payments/" + start.PaymentId.String()
		office.call(http.StatusOK, "GET", path, nil, &out)
		if out.Status.Code != "pending" || out.AmountSantim != 1035000 || out.Invoice.Number != inv.Number {
			t.Errorf("a payment that waits: %+v", out)
		}
		other.refused("another company's payment", http.StatusNotFound, "not_found", "GET", path, nil, nil)
		if back := e.answer(strings.TrimPrefix(start.CheckoutUrl, e.srv.URL), answer); !strings.HasSuffix(back, "/app/billing/payments/"+start.PaymentId.String()) {
			t.Errorf("the checkout sent the payer to %s", back)
		}
		office.call(http.StatusOK, "GET", path, nil, &out)
		return out
	}
	if p := pay("decline"); p.Status.Code != "failed" || read().Pay == nil {
		t.Errorf("a declined payment: %+v", p)
	}
	if p := pay("approve"); p.Status.Label != "Paid" || p.Provider.Label != "telebirr" {
		t.Errorf("a payment: %+v", p)
	}
	if inv := read(); inv.Status.Code != "paid" || inv.PaidAt == nil || inv.Pay != nil || len(inv.Payments) != 2 || inv.PeriodStart == nil {
		t.Errorf("the invoice once paid: %+v", inv)
	}
	office.refused("paying it again", http.StatusConflict, "conflict", "POST", invoice+"/pay", nil, map[string]any{"provider": "telebirr"})
	if bill := office.billing(); bill.Plan.Code != "business" || bill.Plan.PriceSantim == nil || *bill.Plan.PriceSantim != 900000 || !bill.Renews || len(bill.ToPay) != 0 || !slices.Equal(bill.Actions, []string{"stop_renewal"}) || !offer(t, bill, "business").Current {
		t.Errorf("on the plan: %+v", bill)
	}

	other.refused("another company's invoice", http.StatusNotFound, "not_found", "GET", invoice, nil, nil)
	other.refused("paying another company's invoice", http.StatusForbidden, "forbidden", "POST", invoice+"/pay", nil, map[string]any{"provider": "telebirr"}) // before anything is looked up
	desk := office.dispatcher()
	for _, path := range []string{billingPath, invoice} {
		desk.refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
	}
}

// TestPlanChangesAPI (FR-044): a paying company changes its plan and its
// cycle, takes that back, and stops renewing and starts again.
func TestPlanChangesAPI(t *testing.T) {
	e := newEnv(t)
	office := e.subscribed("Changing API", "business", e.operator())
	choose := func(plan, cycle string) (out api.BillingChange) {
		t.Helper()
		office.call(http.StatusOK, "POST", billingPath+"/plan", map[string]any{"plan": plan, "cycle": cycle}, &out)
		return out
	}

	if c := choose("starter", "annual"); c.Invoice != nil || !strings.Contains(orEmpty(c.Message), "Starter") {
		t.Errorf("a smaller plan: %+v", c)
	}
	bill := office.billing()
	if n := bill.NextPeriod; n == nil || n.Plan == nil || n.Plan.Code != "starter" || n.Cycle == nil || n.Cycle.Code != "annual" || !n.From.Equal(*bill.Plan.PeriodEnd) || !offer(t, bill, "starter").Next || bill.Plan.Code != "business" {
		t.Errorf("until the period ends: %+v", bill)
	}
	choose("business", "monthly")
	if bill := office.billing(); bill.NextPeriod != nil {
		t.Errorf("taken back: %+v", bill.NextPeriod)
	}
	office.refused("the plan it has", http.StatusBadRequest, "validation_error", "POST", billingPath+"/plan", nil, map[string]any{"plan": "business", "cycle": "monthly"})

	var change api.BillingChange
	office.call(http.StatusOK, "POST", billingPath+"/cancel", nil, &change)
	if bill := office.billing(); change.Message == nil || bill.Renews || bill.Standing.EndsAt == nil || !slices.Equal(bill.Actions, []string{"resume_renewal"}) || offer(t, bill, "starter").Blocked == nil {
		t.Errorf("renewal off: %+v, %+v", change, bill)
	}
	office.refused("stopping it twice", http.StatusConflict, "conflict", "POST", billingPath+"/cancel", nil, nil)
	office.call(http.StatusOK, "POST", billingPath+"/resume", nil, &change)
	if bill := office.billing(); !bill.Renews || bill.Standing.EndsAt != nil {
		t.Errorf("renewal back on: %+v", bill)
	}
}
