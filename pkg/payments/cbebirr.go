package payments

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// CBEBirr takes payments the way CBE Birr merchants are paid. The payer
// opens CBE Birr, pays Kiflet's merchant ID and quotes the invoice's
// reference. CBE Birr then calls Kiflet three times:
//
//   - query, to ask what the reference owes;
//   - validation, to check the payment before taking the money;
//   - confirmation, once the money is taken.
//
// Kiflet never calls CBE Birr.
//
// CBE Birr does not publish its merchant API. The three steps are those of
// the only public integration package. The field names, the result codes
// and the Basic authentication of CBE Birr's calls are Kiflet's own; they
// are kept in this file, to be matched to CBE's documents at onboarding.
type CBEBirr struct{ cfg CBEBirrConfig }

// CBEBirrConfig is Kiflet's CBE Birr merchant account.
type CBEBirrConfig struct {
	// MerchantID is the short code payers enter.
	MerchantID string
	// Username and Password are what CBE Birr's calls must carry.
	Username string
	Password string
	// StandIn is set when CBE Birr's side is played by a page of this app.
	StandIn bool
}

// NewCBEBirr checks the configuration.
func NewCBEBirr(c CBEBirrConfig) (*CBEBirr, error) {
	if c.MerchantID == "" || c.Username == "" || c.Password == "" {
		return nil, errors.New("CBE Birr: the merchant ID and the callback username and password are all needed")
	}
	return &CBEBirr{cfg: c}, nil
}

// Code is Provider's.
func (*CBEBirr) Code() string { return "cbebirr" }

// Label is Provider's.
func (*CBEBirr) Label() string { return "CBE Birr" }

// Mock is Provider's.
func (c *CBEBirr) Mock() bool { return c.cfg.StandIn }

// Flow is Provider's.
func (*CBEBirr) Flow() Flow { return FlowReference }

// MerchantID is Referenced's.
func (c *CBEBirr) MerchantID() string { return c.cfg.MerchantID }

// CBEBirrQuery is CBE Birr asking what a reference owes.
type CBEBirrQuery struct {
	BillRefNumber     string `json:"BillRefNumber"`
	BusinessShortCode string `json:"BusinessShortCode"`
	MSISDN            string `json:"MSISDN"`
}

// CBEBirrBill answers a query.
type CBEBirrBill struct {
	ResultCode    string `json:"ResultCode"`
	ResultDesc    string `json:"ResultDesc"`
	BillRefNumber string `json:"BillRefNumber,omitempty"`
	Amount        string `json:"Amount,omitempty"`
	Currency      string `json:"Currency,omitempty"`
	CustomerName  string `json:"CustomerName,omitempty"`
	Description   string `json:"Description,omitempty"`
}

// CBEBirrTransaction is a payment CBE Birr is about to make (validation) or
// has made (confirmation).
type CBEBirrTransaction struct {
	TransType   string `json:"TransType"`
	TransID     string `json:"TransID"`
	TransTime   string `json:"TransTime"` // yyyyMMddHHmmss, Ethiopian time
	TransAmount string `json:"TransAmount"`
	// BusinessShortCode is the merchant ID the payer entered.
	BusinessShortCode string `json:"BusinessShortCode"`
	BillRefNumber     string `json:"BillRefNumber"`
	MSISDN            string `json:"MSISDN"`
}

// CBEBirrResult answers a validation or a confirmation.
type CBEBirrResult struct {
	ResultCode        string `json:"ResultCode"`
	ResultDesc        string `json:"ResultDesc"`
	ThirdPartyTransID string `json:"ThirdPartyTransID,omitempty"`
}

// Result codes. 0 accepts; any other refuses, and CBE Birr shows the
// description to the payer.
const (
	CBEBirrOK            = "0"
	CBEBirrUnknownBill   = "1"
	CBEBirrBillPaid      = "2"
	CBEBirrBillClosed    = "3"
	CBEBirrWrongAmount   = "4"
	CBEBirrWrongMerchant = "5"
	CBEBirrInvalid       = "6"
)

// ethiopia is Ethiopian time, which has no daylight saving.
var ethiopia = time.FixedZone("EAT", 3*60*60)

// Handler serves CBE Birr's calls: POST /query, /validation and
// /confirmation, each with the account's Basic credentials. Refusals are
// answered 200 with a result code; only a bad login or an unreadable call
// gets an error status.
func (c *CBEBirr) Handler(l Ledger, fail ErrorWriter) http.Handler {
	h := cbeCalls{account: c, ledger: l}
	mux := http.NewServeMux()
	for path, answer := range map[string]func(*http.Request) (any, error){
		"/query": h.query, "/validation": h.validate, "/confirmation": h.confirm,
	} {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			said, err := answer(r)
			if err != nil {
				fail(w, r, err)
				return
			}
			writeJSON(w, said)
		})
	}
	return c.authenticated(mux, fail)
}

// cbeCalls answers CBE Birr's calls.
type cbeCalls struct {
	account *CBEBirr
	ledger  Ledger
}

func (h cbeCalls) query(r *http.Request) (any, error) {
	var q CBEBirrQuery
	if err := readJSON(r, &q); err != nil {
		return nil, err
	}
	bill, err := h.bill(r.Context(), q.BusinessShortCode, q.BillRefNumber)
	if no, ok := errors.AsType[refusal](err); ok {
		return CBEBirrBill{ResultCode: no.code, ResultDesc: no.desc}, nil
	}
	if err != nil {
		return nil, err
	}
	return CBEBirrBill{
		ResultCode: CBEBirrOK, ResultDesc: "Success", BillRefNumber: q.BillRefNumber,
		Amount: Decimal(bill.Amount), Currency: "ETB", CustomerName: bill.Customer, Description: bill.Description,
	}, nil
}

func (h cbeCalls) validate(r *http.Request) (any, error) {
	t, err := h.transaction(r)
	var bill Bill
	if err == nil {
		bill, err = h.bill(r.Context(), t.BusinessShortCode, t.BillRefNumber)
	}
	if err == nil && t.amount != bill.Amount {
		err = refused(ErrWrongAmount)
	}
	return result(CBEBirrResult{
		ResultCode: CBEBirrOK, ResultDesc: "Accepted", ThirdPartyTransID: bill.InvoiceNumber,
	}, err)
}

func (h cbeCalls) confirm(r *http.Request) (any, error) {
	t, err := h.transaction(r)
	if err == nil {
		err = refused(h.ledger.BillPaid(r.Context(), h.account.Code(), BillPayment{
			Reference: t.BillRefNumber, TransID: t.TransID, Amount: t.amount,
			Payer: t.MSISDN, PaidAt: t.paidAt, Raw: t.raw,
		}))
	}
	return result(CBEBirrResult{ResultCode: CBEBirrOK, ResultDesc: "Success"}, err)
}

// result is the answer about a transaction: ok, unless err refuses it.
func result(ok CBEBirrResult, err error) (any, error) {
	if no, is := errors.AsType[refusal](err); is {
		return CBEBirrResult{ResultCode: no.code, ResultDesc: no.desc}, nil
	}
	return ok, err
}

// bill is what a reference owes the merchant.
func (h cbeCalls) bill(ctx context.Context, merchant, reference string) (Bill, error) {
	if merchant != h.account.cfg.MerchantID {
		return Bill{}, errWrongMerchant
	}
	bill, err := h.ledger.Bill(ctx, h.account.Code(), reference)
	return bill, refused(err)
}

// transaction is what a validation or a confirmation says, read.
type transaction struct {
	CBEBirrTransaction

	amount int64
	paidAt time.Time // zero when it can't be read
	raw    []byte
}

func (h cbeCalls) transaction(r *http.Request) (t transaction, err error) {
	if err := readJSON(r, &t.CBEBirrTransaction); err != nil {
		return t, err
	}
	if t.BusinessShortCode != h.account.cfg.MerchantID {
		return t, errWrongMerchant
	}
	if t.amount, err = ParseDecimal(t.TransAmount); err != nil || t.TransID == "" {
		return t, errNoTransaction
	}
	if at, err := time.ParseInLocation(compactTime, t.TransTime, ethiopia); err == nil {
		t.paidAt = at
	}
	t.raw, err = json.Marshal(t.CBEBirrTransaction)
	return t, err
}

// authenticated lets through the calls that carry the account's credentials.
func (c *CBEBirr) authenticated(next http.Handler, fail ErrorWriter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(c.cfg.Username)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(c.cfg.Password)) == 1
		if !ok || !userOK || !passOK {
			w.Header().Set("WWW-Authenticate", `Basic realm="cbebirr"`)
			fail(w, r, ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refusal is a payment that is refused, as CBE Birr is told.
type refusal struct{ code, desc string }

func (r refusal) Error() string { return r.desc }

var (
	errWrongMerchant = refusal{CBEBirrWrongMerchant, "This is not the merchant's ID."}
	errNoTransaction = refusal{CBEBirrInvalid, "The transaction has no ID or no amount."}
)

// refused is err as a refusal, if it is about the reference.
func refused(err error) error {
	switch {
	case errors.Is(err, ErrUnknownBill):
		return refusal{CBEBirrUnknownBill, "No invoice has this reference."}
	case errors.Is(err, ErrBillPaid):
		return refusal{CBEBirrBillPaid, "This invoice is already paid."}
	case errors.Is(err, ErrBillClosed):
		return refusal{CBEBirrBillClosed, "This invoice was cancelled."}
	case errors.Is(err, ErrWrongAmount):
		return refusal{CBEBirrWrongAmount, "The amount is not what the invoice asks for."}
	}
	return err
}
