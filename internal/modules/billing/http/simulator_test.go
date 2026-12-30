package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/pkg/payments"
)

// ledger plays what billing records of the payments (app.Ledger).
type ledger struct {
	payment  domain.Payment
	provider payments.Provider
	owes     int64
	err      error

	settled payments.Notification
	paid    []payments.BillPayment
}

func (l *ledger) Prompt(_ context.Context, reference string) (domain.Payment, payments.Provider, error) {
	if reference != l.payment.Reference {
		return domain.Payment{}, nil, apperror.NotFound("There is no payment with this reference.")
	}
	return l.payment, l.provider, nil
}

func (l *ledger) Settle(_ context.Context, _ string, n payments.Notification) error {
	l.settled = n
	return l.err
}

func (l *ledger) Bill(_ context.Context, _, reference string) (payments.Bill, error) {
	if reference != "202600007" {
		return payments.Bill{}, payments.ErrUnknownBill
	}
	if len(l.paid) > 0 {
		return payments.Bill{}, payments.ErrBillPaid
	}
	return payments.Bill{InvoiceNumber: "INV-2026-00007", Amount: l.owes, Customer: "Abay Freight"}, l.err
}

func (l *ledger) BillPaid(_ context.Context, _ string, p payments.BillPayment) error {
	l.paid = append(l.paid, p)
	return l.err
}

var quiet = slog.New(slog.DiscardHandler)

// simulator plays telebirr's checkout and CBE Birr's app.
func (l *ledger) simulator(t *testing.T) *Simulator {
	telebirr := payments.NewMock("telebirr", "telebirr", []byte("secret"), func(string) string { return "" })
	if l.provider == nil {
		l.provider = telebirr
	}
	return NewSimulator(SimulatorDeps{
		Ledger: l, Providers: app.Providers{telebirr, cbeBirr(t, true)}, Product: "Kiflet",
		Username: "cbe", Password: "secret", Now: func() time.Time { return now }, Log: quiet,
	})
}

func waiting() *ledger {
	return &ledger{
		payment: domain.Payment{
			ID: uuid.New(), Reference: "PAY-ABC", ProviderRef: new("MOCK-1"), Amount: 1_035_000, Status: domain.PaymentPending,
			InvoiceNumber: "INV-2026-00007", CompanyName: "Abay Freight",
		},
		owes: 1_035_000,
	}
}

// visit opens a page of the simulator's, or sends a form to it.
func visit(s *Simulator, method, path string, form url.Values) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dev/pay/{reference}", s.Checkout)
	mux.HandleFunc("POST /dev/pay/{reference}", s.Answer)
	mux.HandleFunc("/dev/cbebirr", s.CBEBirr)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func shows(t *testing.T, name string, w *httptest.ResponseRecorder, code int, words string) {
	t.Helper()
	if w.Code != code || !strings.Contains(w.Body.String(), words) {
		t.Errorf("%s: %d, want %d with %q in:\n%s", name, w.Code, code, words, w.Body)
	}
}

func TestCheckout(t *testing.T) {
	l := waiting()
	w := visit(l.simulator(t), "GET", "/dev/pay/PAY-ABC", nil)
	shows(t, "a payment that waits", w, 200, "Pay ETB\u00a010,350.00")
	if h := w.Header(); h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Errorf("headers %v", h)
	}
	shows(t, "one that there isn't", visit(l.simulator(t), "GET", "/dev/pay/PAY-X", nil), 404, "no payment with this reference")
	l.payment.Status = domain.PaymentPaid
	shows(t, "one that is paid", visit(l.simulator(t), "GET", "/dev/pay/PAY-ABC", nil), 200, "This payment is already paid")
}

func TestAnswerCheckout(t *testing.T) {
	for answer, status := range map[string]string{"approve": payments.StatusPaid, "decline": payments.StatusFailed} {
		l := waiting()
		w := visit(l.simulator(t), "POST", "/dev/pay/PAY-ABC", url.Values{"answer": {answer}})
		if want := "/app/billing/payments/" + l.payment.ID.String(); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %s, want %s", answer, w.Code, w.Header().Get("Location"), want)
		}
		want := payments.Notification{Reference: "PAY-ABC", ProviderRef: "MOCK-1", Status: status, Amount: 1_035_000}
		if l.settled != want {
			t.Errorf("%s: reported %+v, want %+v", answer, l.settled, want)
		}
	}
	l := waiting()
	shows(t, "a payment that there isn't", visit(l.simulator(t), "POST", "/dev/pay/PAY-X", nil), 404, "no payment")
	l.err = errDown
	shows(t, "a report that fails", visit(l.simulator(t), "POST", "/dev/pay/PAY-ABC", nil), 500, "/notify was answered 500")
	l = waiting()
	l.provider = cbeBirr(t, true) // which has no checkout
	shows(t, "another way to pay", visit(l.simulator(t), "POST", "/dev/pay/PAY-ABC", nil), 404, "")
}

func TestCBEBirrApp(t *testing.T) {
	l := waiting()
	s := l.simulator(t)
	shows(t, "opened", visit(s, "GET", "/dev/cbebirr", nil), 200, "Pay a merchant")
	bill := url.Values{"merchant": {"123456"}, "ref": {" 202600007 "}, "phone": {"0911223344"}}
	shows(t, "looked up", visit(s, "POST", "/dev/cbebirr", bill), 200, "Abay Freight")
	if len(l.paid) != 0 {
		t.Fatalf("looking up paid %+v", l.paid)
	}
	bill.Set("step", "pay")
	w := visit(s, "POST", "/dev/cbebirr", bill)
	if len(l.paid) != 1 {
		t.Fatalf("paid %d times: %s", len(l.paid), w.Body)
	}
	p := l.paid[0]
	if p.Reference != "202600007" || p.Amount != 1_035_000 || p.Payer != "251911223344" || !p.PaidAt.Equal(now) ||
		!strings.HasPrefix(p.TransID, "CB") {
		t.Errorf("paid %+v", p)
	}
	shows(t, "paid", w, 200, p.TransID)
	shows(t, "paid again", visit(s, "POST", "/dev/cbebirr", bill), 200, "already paid")

	bill.Set("ref", "1")
	shows(t, "a reference nobody has", visit(s, "POST", "/dev/cbebirr", bill), 200, "</html>")
	if len(l.paid) != 1 {
		t.Errorf("paid %+v for nothing", l.paid)
	}
}

func TestCBEBirrAppOtherwise(t *testing.T) {
	pay := url.Values{"merchant": {"123456"}, "ref": {"202600007"}, "step": {"pay"}}
	s := waiting().simulator(t)
	s.Password = "wrong"
	shows(t, "not signed in", visit(s, "POST", "/dev/cbebirr", pay), 200, "The call to Kiflet failed: /query was answered 401")

	for name, providers := range map[string]app.Providers{"none": nil, "the real one": {cbeBirr(t, false)}} {
		s := waiting().simulator(t)
		s.Providers = providers
		shows(t, name, visit(s, "GET", "/dev/cbebirr", nil), 404, "")
	}

	// Kiflet's answers, when they aren't what CBE Birr expects.
	page, cbe := &cbeBirrPage{Ref: "202600007", Merchant: "123456", Phone: somePhone}, cbeBirr(t, true)
	if err := s.ask(t.Context(), answers("no JSON"), "/query", 1, new(int)); err == nil || !strings.Contains(err.Error(), "read the answer of /query") {
		t.Errorf("an answer that can't be read: %v", err)
	}
	if err := s.ask(t.Context(), answers("{}"), "/query", make(chan int), nil); err == nil {
		t.Error("a call that can't be written is made")
	}
	if _, err := post(t.Context(), answers(""), call{path: "\x7f"}); err == nil {
		t.Error("a path that can't be is called")
	}
	l := waiting()
	l.err = errDown
	err := l.simulator(t).step(t.Context(), cbe, true, page)
	if err == nil || !strings.HasPrefix(err.Error(), "/query was answered 500") || page.Result != nil {
		t.Errorf("without the database: %v, %+v", err, page)
	}
}

// answers is a handler that answers with some words.
func answers(words string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, words) //nolint:errcheck // to a recorder, which takes everything
	})
}

// Every step that a payer can see.
func TestPages(t *testing.T) {
	bill := &payments.CBEBirrBill{ResultCode: payments.CBEBirrOK, Description: "Invoice INV-1", CustomerName: "Abay Freight"}
	s := waiting().simulator(t)
	for _, c := range []struct {
		name, page string
		data       any
		says       string
	}{
		{"one that failed", "checkout.html", checkoutPage{Pay: domain.Payment{Status: "failed"}}, "This payment is failed"},
		{"CBE Birr opened", "cbebirr.html", cbeBirrPage{Label: "CBE Birr", Merchant: "123456"}, "Pay a merchant"},
		{"a reference looked up", "cbebirr.html", cbeBirrPage{Bill: bill, Amount: 1_250_00}, "Abay Freight"},
		{"one nobody has", "cbebirr.html", cbeBirrPage{Bill: &payments.CBEBirrBill{ResultCode: "1", ResultDesc: "No such bill."}}, "No such bill."},
		{"paid", "cbebirr.html", cbeBirrPage{Bill: bill, Result: &payments.CBEBirrResult{ResultCode: payments.CBEBirrOK, ThirdPartyTransID: "CB42"}}, "CB42"},
		{"refused", "cbebirr.html", cbeBirrPage{Bill: bill, Result: &payments.CBEBirrResult{ResultCode: "1", ResultDesc: "Paid already."}}, "Nothing was taken"},
		{"a call that failed", "cbebirr.html", cbeBirrPage{App: "Kiflet", Error: "answered 500"}, "The call to Kiflet failed: answered 500"},
	} {
		w := httptest.NewRecorder()
		s.show(w, httptest.NewRequest("GET", "/", nil), c.page, c.data)
		shows(t, c.name, w, 200, c.says)
		if !strings.HasSuffix(strings.TrimSpace(w.Body.String()), "</html>") {
			t.Errorf("%s: the page is cut short", c.name)
		}
	}
	w := httptest.NewRecorder()
	s.show(w, httptest.NewRequest("GET", "/", nil), "lost.html", nil)
	shows(t, "a page that there isn't", w, 500, "The page could not be shown.")
}

func TestInternational(t *testing.T) {
	for local, want := range map[string]string{"0911000000": "251911000000", "251911000000": "251911000000", "911": "911"} {
		if got := international(local); got != want {
			t.Errorf("%s is %s, want %s", local, got, want)
		}
	}
}

// The providers' calls, and what they are told of what fails.
func TestCallbacks(t *testing.T) {
	l := waiting()
	mock := payments.NewMock("telebirr", "telebirr", []byte("secret"), nil)
	calls := Callbacks(app.Providers{mock, till{}, cbeBirr(t, true)}, l, quiet)
	if len(calls) != 2 || calls["telebirr"] == nil || calls["cbebirr"] == nil {
		t.Fatalf("answers for %v, want only the ones that call", calls)
	}
	w := httptest.NewRecorder()
	calls["telebirr"].ServeHTTP(w, httptest.NewRequest("POST", "/notify", nil))
	shows(t, "one that isn't signed", w, 401, `"code":"unauthorized"`)

	for _, c := range []struct {
		err  error
		code int
		says string
	}{
		{payments.ErrUnauthorized, 401, "The call could not be verified."},
		{payments.ErrMalformed, 400, "The call could not be read."},
		{apperror.Invalid("amount", "The amount does not match the payment."), 400, "The amount does not match the payment."},
		{apperror.NotFound("Unknown payment reference."), 404, "Unknown payment reference."},
		{errors.New("the disk is full"), 500, "internal"},
	} {
		w := httptest.NewRecorder()
		refuse(quiet)(w, httptest.NewRequest("POST", "/notify", nil), c.err)
		shows(t, c.err.Error(), w, c.code, c.says)
	}
}
