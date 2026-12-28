package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// The pages that stand in for a payment provider, at every step a payer can
// see.
func TestDevPages(t *testing.T) {
	s := &Server{log: logger.Discard()}
	bill := &payments.CBEBirrBill{ResultCode: payments.CBEBirrOK, Description: "Invoice INV-1", CustomerName: "Abay Haulage"}
	for _, c := range []struct {
		name, page string
		data       any
		says       string
	}{
		{"a payment waiting", "checkout.html", checkoutPage{App: "Kiflet", Label: "telebirr", Pay: db.GetPaymentByReferenceRow{Status: "pending", AmountSantim: 1_250_00}}, "Pay ETB\u00a01,250.00"},
		{"one already paid", "checkout.html", checkoutPage{Label: "telebirr", Pay: db.GetPaymentByReferenceRow{Status: "paid"}}, "This payment is already paid"},
		{"CBE Birr opened", "cbebirr.html", cbeBirrPage{Label: "CBE Birr", Merchant: "123456"}, "Pay a merchant"},
		{"a reference looked up", "cbebirr.html", cbeBirrPage{Bill: bill, Amount: 1_250_00}, "Abay Haulage"},
		{"a reference nobody has", "cbebirr.html", cbeBirrPage{Bill: &payments.CBEBirrBill{ResultCode: "1", ResultDesc: "No such bill."}}, "No such bill."},
		{"paid", "cbebirr.html", cbeBirrPage{Bill: bill, Result: &payments.CBEBirrResult{ResultCode: payments.CBEBirrOK, ThirdPartyTransID: "CB42"}}, "CB42"},
		{"refused", "cbebirr.html", cbeBirrPage{Bill: bill, Result: &payments.CBEBirrResult{ResultCode: "1", ResultDesc: "Paid already."}}, "Nothing was taken"},
		{"a call that failed", "cbebirr.html", cbeBirrPage{App: "Kiflet", Error: "answered 500"}, "The call to Kiflet failed: answered 500"},
	} {
		w := httptest.NewRecorder()
		s.devPage(w, c.page, c.data)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.says) || !strings.HasSuffix(strings.TrimSpace(w.Body.String()), "</html>") {
			t.Errorf("%s: %d, want %q in:\n%s", c.name, w.Code, c.says, w.Body)
		}
	}
}
