//go:build e2e

package e2e

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// TestPayingWithTelebirr (FR-044): a company pays its invoice at telebirr's
// checkout. The app sends the payer there, the payer approves with their
// PIN, telebirr notifies the app over HTTPS at its public address and sends
// the payer back, and the receipt is emailed.
func TestPayingWithTelebirr(t *testing.T) {
	office := signUp(t, "Telebirr Paying Freight")
	due := choosePlan(office, "starter")
	var started struct {
		CheckoutURL string `json:"checkout_url"`
		PaymentID   string `json:"payment_id"`
	}
	office.call(http.StatusCreated, http.MethodPost, invoices+due.ID+"/pay", map[string]any{"provider": "telebirr"}, &started)
	if !strings.HasPrefix(started.CheckoutURL, sandboxURL+"/telebirr/checkout?") {
		t.Fatalf("paying goes to %q, want telebirr's checkout", started.CheckoutURL)
	}

	payer := newBrowser(t)
	page := payer.get(started.CheckoutURL)
	form := checkoutFormRe.FindStringSubmatch(page.Body)
	if page.Status != http.StatusOK || form == nil {
		t.Fatalf("telebirr's checkout: status %d", page.Status)
	}
	before := phoneOf(t, office.phone).Telebirr
	p := payer.post(sandboxURL+form[1], url.Values{"action": {"pay"}, "phone": {office.phone}, "pin": {walletPIN}})
	if p.Status != http.StatusSeeOther || p.Location != appURL+"/app/billing/payments/"+started.PaymentID {
		t.Fatalf("paying at the checkout: status %d to %q, want the payment's page", p.Status, p.Location)
	}
	var payment struct {
		Status struct{ Code string }
	}
	if office.call(http.StatusOK, http.MethodGet, "/api/v1/payments/"+started.PaymentID, nil, &payment); payment.Status.Code != "paid" {
		t.Errorf("the payment is %q, want paid", payment.Status.Code)
	}
	if got := readInvoice(office, due.ID); got.Status.Code != "paid" {
		t.Errorf("the invoice is %q, want paid", got.Status.Code)
	}
	waitForEmail(t, office.email, "Receipt for invoice "+due.Number)
	if after := phoneOf(t, office.phone).Telebirr; after >= before {
		t.Errorf("the payer's wallet went from %d to %d santim", before, after)
	}
}

// TestPayingWithCBEBirr (FR-044): a company pays by reference from a CBE
// Birr wallet. CBE Birr's servers ask the app about the reference, check the
// amount and confirm the payment, each over HTTPS with their login.
func TestPayingWithCBEBirr(t *testing.T) {
	office := signUp(t, "Reference Paying Freight")
	due := choosePlan(office, "starter")
	if len(due.Pay.ByPhone) != 1 || due.Pay.ByPhone[0].Reference == "" {
		t.Fatalf("the invoice gives no reference to pay with CBE Birr: %+v", due)
	}
	bill := map[string]any{"phone": office.phone, "reference": due.Pay.ByPhone[0].Reference, "pin": walletPIN}

	var res struct {
		Error   string `json:"error"`
		Payment struct {
			TransID string `json:"trans_id"`
		} `json:"payment"`
	}
	if code := sandbox(t, http.MethodPost, "/api/cbebirr/payments", bill, &res); code != http.StatusOK || res.Payment.TransID == "" {
		t.Fatalf("paying by reference: status %d, %q", code, res.Error)
	}
	if got := readInvoice(office, due.ID); got.Status.Code != "paid" {
		t.Errorf("the invoice is %q, want paid", got.Status.Code)
	}
	waitForEmail(t, office.email, "Receipt for invoice "+due.Number)

	// Paid already: CBE Birr is told so, and takes nothing more.
	before := phoneOf(t, office.phone).CBEBirr
	if code := sandbox(t, http.MethodPost, "/api/cbebirr/payments", bill, &res); code == http.StatusOK {
		t.Error("an invoice already paid was paid again")
	}
	if after := phoneOf(t, office.phone).CBEBirr; after != before {
		t.Errorf("paying a paid invoice took %d santim", before-after)
	}
}

var checkoutFormRe = regexp.MustCompile(`<form[^>]*action="(/telebirr/checkout/[^"]+)"`)

const invoices = "/api/v1/invoices/"

type invoice struct {
	ID     string
	Number string
	Status struct{ Code string }
	Pay    struct {
		ByPhone []struct{ Reference string } `json:"by_phone"`
	}
}

func readInvoice(b *browser, id string) (out invoice) {
	b.t.Helper()
	b.call(http.StatusOK, http.MethodGet, invoices+id, nil, &out)
	return out
}

// choosePlan moves a company onto a plan and returns the invoice for it.
func choosePlan(b *browser, plan string) invoice {
	b.t.Helper()
	var change struct{ Invoice struct{ ID string } }
	b.call(http.StatusOK, http.MethodPost, "/api/v1/billing/plan", map[string]any{"plan": plan, "cycle": "monthly"}, &change)
	return readInvoice(b, change.Invoice.ID)
}
