package http

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kiflet/backend/pkg/payments"
)

// cbeBirrPage is what the page that plays CBE Birr's app shows: what was typed, and how CBE
// Birr's last step went.
type cbeBirrPage struct {
	App      string
	Label    string
	Merchant string
	Ref      string
	Phone    string
	Bill     *payments.CBEBirrBill
	Amount   int64
	Result   *payments.CBEBirrResult
	Error    string
}

// CBEBirr plays CBE Birr: the payer keying in the merchant's ID and the invoice's reference,
// and CBE Birr's servers calling Kiflet about it.
func (s *Simulator) CBEBirr(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.Providers.Find("cbebirr")
	cbe, isCBE := provider.(*payments.CBEBirr)
	if !ok || !isCBE || !cbe.Mock() {
		http.NotFound(w, r)
		return
	}
	page := cbeBirrPage{
		App: s.Product, Label: cbe.Label(),
		Merchant: cmp.Or(r.FormValue("merchant"), cbe.MerchantID()), Ref: r.FormValue("ref"),
		Phone: cmp.Or(r.FormValue("phone"), somePhone),
	}
	if r.Method == http.MethodPost {
		if err := s.step(r.Context(), cbe, r.PostFormValue("step") == "pay", &page); err != nil {
			page.Error = err.Error()
		}
	}
	s.show(w, r, "cbebirr.html", page)
}

// step looks the reference up and, when it is to be paid, pays it: CBE Birr has the
// transaction validated, then confirms it.
func (s *Simulator) step(ctx context.Context, cbe *payments.CBEBirr, pay bool, page *cbeBirrPage) error {
	to := cbe.Handler(s.Ledger, refuse(s.Log))
	q := payments.CBEBirrQuery{
		BillRefNumber: strings.TrimSpace(page.Ref), BusinessShortCode: strings.TrimSpace(page.Merchant),
		MSISDN: international(page.Phone),
	}
	var bill payments.CBEBirrBill
	if err := s.ask(ctx, to, "/query", q, &bill); err != nil {
		return err
	}
	page.Bill = &bill
	if bill.ResultCode != payments.CBEBirrOK {
		return nil
	}
	amount, err := payments.ParseDecimal(bill.Amount)
	if err != nil {
		return fmt.Errorf("the amount of the bill: %w", err)
	}
	page.Amount = amount
	if !pay {
		return nil
	}
	id := make([]byte, 5)
	rand.Read(id)
	paid := payments.CBEBirrTransaction{
		TransType: "Pay Bill", TransID: "CB" + strings.ToUpper(hex.EncodeToString(id)),
		TransTime:   s.Now().In(time.FixedZone("EAT", 3*60*60)).Format("20060102150405"),
		TransAmount: bill.Amount, BusinessShortCode: q.BusinessShortCode, BillRefNumber: q.BillRefNumber,
		MSISDN: q.MSISDN,
	}
	var result payments.CBEBirrResult
	if err := s.ask(ctx, to, "/validation", paid, &result); err != nil {
		return err
	}
	if result.ResultCode == payments.CBEBirrOK {
		if err := s.ask(ctx, to, "/confirmation", paid, &result); err != nil {
			return err
		}
		result.ThirdPartyTransID = paid.TransID
	}
	page.Result = &result
	return nil
}

// ask makes one of CBE Birr's calls, signed in as its servers are.
func (s *Simulator) ask(ctx context.Context, to http.Handler, path string, said, answer any) error {
	body, err := json.Marshal(said)
	if err != nil {
		return fmt.Errorf("call %s: %w", path, err)
	}
	b, err := post(ctx, to, call{
		path: path, contentType: "application/json", body: body, username: s.Username, password: s.Password,
	})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, answer); err != nil {
		return fmt.Errorf("read the answer of %s: %w", path, err)
	}
	return nil
}

// international is a local phone number as CBE Birr writes it: 0911000000 is 251911000000.
func international(local string) string {
	const digits = 10
	if len(local) == digits && local[0] == '0' {
		return "251" + local[1:]
	}
	return local
}
