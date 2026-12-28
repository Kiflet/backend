package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// devPages are the pages that stand in for a payment provider's own while
// payments are simulated.
var devPages = template.Must(template.New("").Funcs(template.FuncMap{
	"birr": func(santim int64) string { return "ETB\u00a0" + payments.FormatETB(santim) },
}).ParseFS(embedded, "templates/*.html"))

// checkoutPage is what the stand-in for a provider's checkout shows.
type checkoutPage struct {
	App, Label string
	Pay        db.GetPaymentByReferenceRow
}

// cbeBirrPage is what the stand-in for CBE Birr's app shows: what was typed,
// and how CBE Birr's last step went.
type cbeBirrPage struct {
	App, Label           string
	Merchant, Ref, Phone string
	Bill                 *payments.CBEBirrBill
	Amount               int64
	Result               *payments.CBEBirrResult
	Error                string
}

// devPage shows one of them.
func (s *Server) devPage(w http.ResponseWriter, name string, data any) {
	var page bytes.Buffer
	if err := devPages.ExecuteTemplate(&page, name, data); err != nil {
		s.log.Error("render", logger.Err(err), slog.String("page", name))
		http.Error(w, "The page could not be shown.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(page.Bytes())
}

// devFailed says why a stand-in could not go on.
func (s *Server) devFailed(w http.ResponseWriter, r *http.Request, err error) {
	if e, ok := service.AsError(err); ok {
		http.Error(w, e.Message, e.Kind.HTTPStatus())
		return
	}
	s.log.ErrorContext(r.Context(), "simulated payment", logger.Err(err), slog.String("path", apihttp.LogPath(r)))
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// devPaymentPage stands in for a checkout provider's payment page while
// payments are simulated. Pay sends Kiflet its signed notification.
func (s *Server) devPaymentPage(w http.ResponseWriter, r *http.Request) {
	pay, prov, err := s.svc.Billing.PaymentPrompt(r.Context(), chi.URLParam(r, "reference"))
	if err != nil {
		s.devFailed(w, r, err)
		return
	}
	s.devPage(w, "checkout.html", checkoutPage{App: s.cfg.AppName, Label: prov.Label(), Pay: pay})
}

// devPaymentAnswer pays or cancels a simulated payment the way the provider
// would: a signed notification to the handler a real provider's reaches,
// then back to the payment page.
func (s *Server) devPaymentAnswer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pay, prov, err := s.svc.Billing.PaymentPrompt(ctx, chi.URLParam(r, "reference"))
	if err != nil {
		s.devFailed(w, r, err)
		return
	}
	mock, ok := prov.(*payments.Mock)
	if !ok {
		http.NotFound(w, r)
		return
	}
	n := payments.Notification{Reference: pay.Reference, ProviderRef: deref(pay.ProviderRef), Status: payments.StatusFailed, Amount: pay.AmountSantim}
	if r.PostFormValue("answer") == "approve" {
		n.Status = payments.StatusPaid
	}
	form := url.Values{
		"reference": {n.Reference}, "provider_ref": {n.ProviderRef}, "status": {n.Status},
		"amount": {strconv.FormatInt(n.Amount, 10)}, "signature": {mock.Sign(n)},
	}
	res, err := call(ctx, mock.Handler(s.svc.Billing, s.paymentFail), "/notify", "application/x-www-form-urlencoded",
		[]byte(form.Encode()), nil)
	if err == nil && res.code != http.StatusOK {
		err = fmt.Errorf("the notification was answered %d: %s", res.code, res.body.String())
	}
	if err != nil {
		s.devFailed(w, r, err)
		return
	}
	http.Redirect(w, r, "/app/billing/payments/"+pay.ID.String(), http.StatusSeeOther)
}

// devCBEBirr plays CBE Birr while it is a stand-in: the payer keying in the
// merchant ID and the invoice's reference, and CBE Birr's servers making
// their calls to the real handler, logged in as CBE Birr would be.
func (s *Server) devCBEBirr(w http.ResponseWriter, r *http.Request) {
	prov, ok := s.svc.Billing.Provider("cbebirr")
	cbe, isCBE := prov.(*payments.CBEBirr)
	if !ok || !isCBE || !prov.Mock() {
		http.NotFound(w, r)
		return
	}
	page := cbeBirrPage{
		App: s.cfg.AppName, Label: prov.Label(),
		Merchant: cmp.Or(r.FormValue("merchant"), cbe.MerchantID()), Ref: r.FormValue("ref"),
		Phone: cmp.Or(r.FormValue("phone"), "0911000000"),
	}
	if r.Method == http.MethodPost {
		s.cbeStep(r.Context(), cbe, r.PostFormValue("step"), &page)
	}
	s.devPage(w, "cbebirr.html", page)
}

// cbeStep makes the calls of one step on the CBE Birr page: look the
// reference up, or pay it (validation, then confirmation).
func (s *Server) cbeStep(ctx context.Context, cbe *payments.CBEBirr, step string, page *cbeBirrPage) {
	h := cbe.Handler(s.svc.Billing, s.paymentFail)
	msisdn := page.Phone
	if len(msisdn) == 10 && msisdn[0] == '0' {
		msisdn = "251" + msisdn[1:]
	}
	var bill payments.CBEBirrBill
	q := payments.CBEBirrQuery{BillRefNumber: strings.TrimSpace(page.Ref), BusinessShortCode: strings.TrimSpace(page.Merchant), MSISDN: msisdn}
	if err := s.cbeCall(ctx, h, "/query", q, &bill); err != nil {
		page.Error = err.Error()
		return
	}
	page.Bill = &bill
	page.Amount, _ = payments.ParseDecimal(bill.Amount)
	if bill.ResultCode != payments.CBEBirrOK || step != "pay" {
		return
	}
	id := make([]byte, 5)
	_, _ = rand.Read(id)
	tx := payments.CBEBirrTransaction{
		TransType: "Pay Bill", TransID: "CB" + strings.ToUpper(hex.EncodeToString(id)),
		TransTime:   time.Now().In(time.FixedZone("EAT", 3*60*60)).Format("20060102150405"),
		TransAmount: bill.Amount, BusinessShortCode: q.BusinessShortCode, BillRefNumber: q.BillRefNumber, MSISDN: msisdn,
	}
	var res payments.CBEBirrResult
	if err := s.cbeCall(ctx, h, "/validation", tx, &res); err != nil {
		page.Error = err.Error()
		return
	}
	if res.ResultCode == payments.CBEBirrOK {
		if err := s.cbeCall(ctx, h, "/confirmation", tx, &res); err != nil {
			page.Error = err.Error()
			return
		}
		res.ThirdPartyTransID = tx.TransID
	}
	page.Result = &res
}

// cbeCall makes one of CBE Birr's calls to its handler, in-process.
func (s *Server) cbeCall(ctx context.Context, h http.Handler, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	login := func(req *http.Request) {
		req.SetBasicAuth(s.cfg.Payments.CBEBirr.CallbackUsername, s.cfg.Payments.CBEBirr.CallbackPassword)
	}
	res, err := call(ctx, h, path, "application/json", b, login)
	if err != nil {
		return err
	}
	if res.code != http.StatusOK {
		return fmt.Errorf("%s was answered %d: %s", path, res.code, strings.TrimSpace(res.body.String()))
	}
	return json.Unmarshal(res.body.Bytes(), out)
}

// call posts to a provider's handler in-process, for the pages that play
// the provider, and keeps its answer.
func call(ctx context.Context, h http.Handler, path, contentType string, body []byte, prepare func(*http.Request)) (*recorder, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if prepare != nil {
		prepare(req)
	}
	res := &recorder{header: http.Header{}}
	h.ServeHTTP(res, req)
	if res.code == 0 {
		res.code = http.StatusOK
	}
	return res, nil
}

// recorder is an http.ResponseWriter that keeps the answer.
type recorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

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
