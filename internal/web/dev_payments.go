package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/pkg/payments"
)

// devPaymentPage stands in for a checkout provider's payment page while
// payments are simulated. Pay sends Kiflet its signed notification.
func (s *Server) devPaymentPage(w http.ResponseWriter, r *http.Request) {
	pay, prov, err := s.svc.Billing.PaymentPrompt(r.Context(), chi.URLParam(r, "reference"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, prov.Label()+" payment", "", map[string]any{"Pay": pay, "Label": prov.Label()})
	s.render(w, r, http.StatusOK, "public/pay_prompt", v)
}

// devPaymentAnswer pays or cancels a simulated payment the way the provider
// would: a signed notification to the handler a real provider's reaches,
// then back to the payment page.
func (s *Server) devPaymentAnswer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pay, prov, err := s.svc.Billing.PaymentPrompt(ctx, chi.URLParam(r, "reference"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	mock, ok := prov.(*payments.Mock)
	if !ok {
		s.notFound(w, r)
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
		s.fail(w, r, err)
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
		s.notFound(w, r)
		return
	}
	in := url.Values{"merchant": {r.FormValue("merchant")}, "ref": {r.FormValue("ref")}, "phone": {r.FormValue("phone")}}
	if in.Get("merchant") == "" {
		in.Set("merchant", cbe.MerchantID())
	}
	if in.Get("phone") == "" {
		in.Set("phone", "0911000000")
		if me := principal(r); me != nil && me.Phone != "" {
			in.Set("phone", me.Phone)
		}
	}
	data := map[string]any{"Label": prov.Label()}
	if r.Method == http.MethodPost {
		step, bill, result, problem := s.cbeStep(r.Context(), cbe, r.PostFormValue("step"), in)
		data["Step"], data["Result"], data["Error"] = step, result, problem
		if bill != nil {
			data["Bill"] = bill
			data["Amount"], _ = payments.ParseDecimal(bill.Amount)
		}
	}
	v := s.view(w, r, prov.Label()+" payment", "", data)
	v.Form = in
	s.render(w, r, http.StatusOK, "public/cbebirr_dev", v)
}

// cbeStep makes the calls of one step on the CBE Birr page: look the
// reference up, or pay it (validation, then confirmation).
func (s *Server) cbeStep(ctx context.Context, cbe *payments.CBEBirr, step string, in url.Values) (string, *payments.CBEBirrBill, *payments.CBEBirrResult, string) {
	h := cbe.Handler(s.svc.Billing, s.paymentFail)
	msisdn := in.Get("phone")
	if len(msisdn) == 10 && msisdn[0] == '0' {
		msisdn = "251" + msisdn[1:]
	}
	var bill payments.CBEBirrBill
	q := payments.CBEBirrQuery{BillRefNumber: strings.TrimSpace(in.Get("ref")), BusinessShortCode: strings.TrimSpace(in.Get("merchant")), MSISDN: msisdn}
	if err := s.cbeCall(ctx, h, "/query", q, &bill); err != nil {
		return "query", nil, nil, err.Error()
	}
	if bill.ResultCode != payments.CBEBirrOK || step != "pay" {
		return "query", &bill, nil, ""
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
		return "pay", &bill, nil, err.Error()
	}
	if res.ResultCode == payments.CBEBirrOK {
		if err := s.cbeCall(ctx, h, "/confirmation", tx, &res); err != nil {
			return "pay", &bill, nil, err.Error()
		}
		res.ThirdPartyTransID = tx.TransID
	}
	return "pay", &bill, &res, ""
}

// cbeCall makes one of CBE Birr's calls to its handler, in-process.
func (s *Server) cbeCall(ctx context.Context, h http.Handler, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	login := func(req *http.Request) {
		req.SetBasicAuth(s.cfg.CBEBirr.CallbackUsername, s.cfg.CBEBirr.CallbackPassword)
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
