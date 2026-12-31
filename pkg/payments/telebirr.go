package payments

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kiflet/backend/pkg/tracing"
)

const (
	telebirrTimeout = 20 * time.Second
	// maxTelebirrAnswer is the most of an answer that is read.
	maxTelebirrAnswer = 1 << 20
	// tokenLasts is the longest that an API token is kept, and tokenMargin how long
	// before its end it is replaced.
	tokenLasts  = time.Hour
	tokenMargin = 5 * time.Minute
)

// Telebirr takes payments through telebirr's web checkout, its H5 C2B
// integration. Kiflet creates an order with telebirr's payment server and
// sends the payer to telebirr's checkout page, where they pay with their
// phone number and PIN. telebirr then reports the result to the
// notification URL. A lost report is made up for by asking about the order.
//
// The calls follow telebirr's published integration guide. Two things it
// leaves open each live in one place, to check against the merchant
// portal: the signature padding (pss) and the order states
// (telebirrOutcome). Answers to Kiflet's own calls arrive over the HTTPS
// connection it opened, so their signatures aren't checked; notifications,
// which anyone could send, are.
type Telebirr struct {
	cfg      TelebirrConfig
	key      *rsa.PrivateKey // ours: signs requests
	pub      *rsa.PublicKey  // telebirr's: checks notifications
	checkout string
	client   *http.Client

	mu         sync.Mutex
	token      string
	tokenUntil time.Time
}

// TelebirrConfig is what telebirr's merchant portal issues.
type TelebirrConfig struct {
	// APIURL is the payment gateway, which /payment/v1/… follows.
	APIURL string
	// CheckoutURL is the web checkout page; the signed order is appended to
	// it as a query.
	CheckoutURL string
	// FabricAppID and AppSecret obtain the API token.
	FabricAppID string
	AppSecret   string
	// MerchantAppID and MerchantCode identify Kiflet in orders.
	MerchantAppID string
	MerchantCode  string
	// PrivateKey is ours and PublicKey telebirr's: PEM, or the bare base64
	// the portal shows.
	PrivateKey []byte
	PublicKey  []byte
	// Client makes the API calls; nil is a client with a 20-second timeout.
	Client *http.Client
	Now    func() time.Time
}

// NewTelebirr checks the configuration and reads the keys.
func NewTelebirr(c TelebirrConfig) (*Telebirr, error) {
	var missing []string
	for name, v := range map[string]string{
		"API URL": c.APIURL, "checkout URL": c.CheckoutURL, "fabric app ID": c.FabricAppID, "app secret": c.AppSecret,
		"merchant app ID": c.MerchantAppID, "merchant code": c.MerchantCode,
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("telebirr: missing %s", strings.Join(missing, ", "))
	}
	key, err := parsePrivateKey(c.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("telebirr private key: %w", err)
	}
	pub, err := parsePublicKey(c.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("telebirr public key: %w", err)
	}
	u, err := url.Parse(c.CheckoutURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("telebirr checkout URL %q is not a URL", c.CheckoutURL)
	}
	t := &Telebirr{cfg: c, key: key, pub: pub, client: c.Client}
	t.cfg.APIURL = strings.TrimRight(c.APIURL, "/")
	switch {
	case !strings.Contains(c.CheckoutURL, "?"):
		t.checkout = c.CheckoutURL + "?"
	case strings.HasSuffix(c.CheckoutURL, "?"), strings.HasSuffix(c.CheckoutURL, "&"):
		t.checkout = c.CheckoutURL
	default:
		t.checkout = c.CheckoutURL + "&"
	}
	if t.client == nil {
		t.client = &http.Client{Timeout: telebirrTimeout, Transport: tracing.Transport("telebirr", nil)}
	}
	return t, nil
}

// Code is Provider's.
func (*Telebirr) Code() string { return "telebirr" }

// Label is Provider's.
func (*Telebirr) Label() string { return "telebirr" }

// Mock is Provider's.
func (*Telebirr) Mock() bool { return false }

// Flow is Provider's.
func (*Telebirr) Flow() Flow { return FlowCheckout }

// Start creates the order (preOrder) and returns the checkout page for it.
func (t *Telebirr) Start(ctx context.Context, c Charge) (Checkout, error) {
	biz := map[string]string{
		"notify_url":      c.NotifyURL,
		"appid":           t.cfg.MerchantAppID,
		"merch_code":      t.cfg.MerchantCode,
		"merch_order_id":  orderID(c.Reference),
		"trade_type":      "Checkout",
		"title":           orderTitle(c.Description),
		"total_amount":    Decimal(c.Amount),
		"trans_currency":  "ETB",
		"timeout_express": timeoutExpress(c.Timeout),
		"business_type":   "BuyGoods",
	}
	if c.ReturnURL != "" {
		biz["redirect_url"] = c.ReturnURL
	}
	res, err := t.call(ctx, "/payment/v1/merchant/preOrder", "payment.preorder", biz)
	if err != nil {
		return Checkout{}, err
	}
	prepay := string(res["prepay_id"])
	if prepay == "" {
		return Checkout{}, errors.New("telebirr preOrder: no prepay_id in the answer")
	}
	raw, err := t.rawRequest(prepay)
	if err != nil {
		return Checkout{}, err
	}
	return Checkout{ProviderRef: prepay, RedirectURL: t.checkout + raw + "&version=1.0&trade_type=Checkout"}, nil
}

// rawRequest is the signed order the checkout page opens with. As in
// telebirr's guide, version and trade_type follow it unsigned.
func (t *Telebirr) rawRequest(prepayID string) (string, error) {
	fields := map[string]string{
		"appid": t.cfg.MerchantAppID, "merch_code": t.cfg.MerchantCode, "nonce_str": nonce(),
		"prepay_id": prepayID, "timestamp": strconv.FormatInt(t.cfg.Now().Unix(), 10),
	}
	sig, err := signFields(t.key, fields)
	if err != nil {
		return "", err
	}
	var q []string
	for _, k := range []string{"appid", "merch_code", "nonce_str", "prepay_id", "timestamp"} {
		q = append(q, k+"="+url.QueryEscape(fields[k]))
	}
	q = append(q, "sign="+url.QueryEscape(sig), "sign_type="+signType)
	return strings.Join(q, "&"), nil
}

// Query asks how the order for one of our references ended (queryOrder).
func (t *Telebirr) Query(ctx context.Context, reference string) (Notification, bool, error) {
	res, err := t.call(ctx, "/payment/v1/merchant/queryOrder", "payment.queryorder", map[string]string{
		"appid": t.cfg.MerchantAppID, "merch_code": t.cfg.MerchantCode, "merch_order_id": orderID(reference),
	})
	if err != nil {
		return Notification{}, false, err
	}
	status, done := telebirrOutcome[string(res["order_status"])]
	if !done {
		return Notification{}, false, nil
	}
	n := Notification{
		Reference:   reference,
		ProviderRef: string(cmp.Or(res["payment_order_id"], res["trans_id"])),
		Status:      status,
	}
	if status == StatusPaid {
		if n.Amount, err = ParseDecimal(string(res["total_amount"])); err != nil {
			return Notification{}, false, fmt.Errorf("telebirr queryOrder: %w", err)
		}
	}
	return n, true, nil
}

// Handler serves POST /notify, where telebirr reports how an order ended.
func (t *Telebirr) Handler(l Ledger, fail ErrorWriter) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /notify", func(w http.ResponseWriter, r *http.Request) {
		n, done, err := t.notification(r)
		if err == nil && done {
			err = l.Settle(r.Context(), t.Code(), n)
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, map[string]string{"code": "0", "msg": "success"})
	})
	return mux
}

// notification reads telebirr's report and checks that it is signed with
// telebirr's key and is about one of our orders. done is false for a state
// that isn't final.
func (t *Telebirr) notification(r *http.Request) (Notification, bool, error) {
	fields, err := readFields(r)
	if err != nil {
		return Notification{}, false, err
	}
	if err := verifyFields(t.pub, fields, fields["sign"]); err != nil {
		return Notification{}, false, err
	}
	if fields["appid"] != t.cfg.MerchantAppID || fields["merch_code"] != t.cfg.MerchantCode {
		return Notification{}, false, fmt.Errorf("%w: it is for another merchant", ErrBadSignature)
	}
	status, done := telebirrOutcome[fields["trade_status"]]
	if !done {
		return Notification{}, false, nil
	}
	n := Notification{
		Reference:   referenceOf(fields["merch_order_id"]),
		ProviderRef: cmp.Or(fields["payment_order_id"], fields["trans_id"]),
		Status:      status,
	}
	if status == StatusPaid {
		if n.Amount, err = ParseDecimal(fields["total_amount"]); err != nil {
			return Notification{}, false, fmt.Errorf("%w: %w", ErrMalformed, err)
		}
	}
	return n, true, nil
}

// telebirrOutcome maps telebirr's trade and order states to ours. The guide
// names only Completed. The others are the usual names for an order that
// failed, expired or was cancelled, still to be checked against the
// merchant portal. Any other state, such as Paying, leaves the payment open.
var telebirrOutcome = map[string]string{
	"Completed": StatusPaid, "PAY_SUCCESS": StatusPaid, "SUCCESS": StatusPaid,
	"Failure": StatusFailed, "FAILED": StatusFailed, "PAY_FAILED": StatusFailed,
	"Expired": StatusFailed, "ORDER_CLOSED": StatusFailed, "CLOSED": StatusFailed,
	"Canceled": StatusFailed, "Cancelled": StatusFailed,
}

// orderID is a reference as telebirr's merch_order_id, which takes letters
// and digits only: PAY-AB12 becomes PAYAB12.
func orderID(reference string) string { return strings.ReplaceAll(reference, "-", "") }

// referenceOf puts back the dash orderID removed from Kiflet's PAY-
// references.
func referenceOf(orderID string) string {
	if strings.HasPrefix(orderID, "PAY") && !strings.Contains(orderID, "-") {
		return "PAY-" + orderID[3:]
	}
	return orderID
}

// orderTitle keeps a description to the letters, digits and spaces that
// telebirr's titles take.
func orderTitle(s string) string {
	title := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, s)), " ")
	if r := []rune(title); len(r) > 512 {
		title = string(r[:512])
	}
	return title
}

// timeoutExpress is a timeout as telebirr takes it: whole minutes from 1 to
// 120, such as "30m".
func timeoutExpress(d time.Duration) string {
	m := int(d / time.Minute)
	if m < 1 || m > 120 {
		m = 120
	}
	return strconv.Itoa(m) + "m"
}

// nonce is a random string of 32 letters and digits.
func nonce() string { return (rand.Text() + rand.Text())[:32] }
