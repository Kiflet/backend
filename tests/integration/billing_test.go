//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/payments"
)

// TestTrialEndMakesTheAccountReadOnly (FR-043): once the free trial is over
// nothing new starts until a plan is chosen, but what is on the road
// finishes and everything can still be seen.
func TestTrialEndMakesTheAccountReadOnly(t *testing.T) {
	e := newEnv(t)
	office := e.company("Lapsed Trial Transport")
	driverID, phone, pin := office.addDriver("Abebe Kebede")
	onRoad, _ := office.book("Addis Ababa", "Adama", driverID)
	waiting, _ := office.book("Addis Ababa", "Dire Dawa", "")
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), onRoad, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}

	office.endTrial()
	if st := office.me().Standing; st.State != "trial_ended" || !st.ReadOnly {
		t.Errorf("after the trial: %+v", st)
	}
	for path, body := range map[string]fields{
		shipmentsPath:     booking(),
		"/api/v1/drivers": {"full_name": "Late Driver", "phone": phoneNumber()},
		shipmentsPath + "/" + waiting + "/assign": {"driver_id": driverID},
	} {
		office.refusedSaying("read-only", http.StatusPaymentRequired, "POST", path, body)
	}

	// The load on the road is delivered as usual.
	if r := d.status(clientID(), onRoad, "arrived"); !r.OK {
		t.Fatalf("arrive: %+v", r)
	}
	if r := d.pod(service.SyncPOD{ShipmentID: onRoad, RecipientName: "Meseret Tadesse"}); !r.OK {
		t.Fatalf("proof of delivery after the trial: %+v", r)
	}
	if st := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, onRoad); st != "delivered" {
		t.Errorf("the load on the road is %s, want delivered", st)
	}
	for _, path := range []string{shipmentsPath + "/board", "/api/v1/reports", billingPath} {
		office.call(http.StatusOK, "GET", path, nil, nil)
	}
}

// TestPayingForAPlan (FR-043, FR-044): a company on its trial pays for a
// plan at a checkout, and the plan starts when the trial ends. The
// provider's notifications are checked, and repeats change nothing.
func TestPayingForAPlan(t *testing.T) {
	e := newEnv(t)
	office := e.company("Paying Freight")
	invoiceID := office.choose("business", "monthly")
	number, trialEnds := office.invoice(invoiceID).Number, office.billing().Standing.TrialEndsAt
	e.received("email", office.email, number)
	if again := office.choose("business", "monthly"); again != invoiceID {
		t.Errorf("choosing the same plan again issued another invoice")
	}

	// Receipts go by email, so the address must be confirmed first; and CBE
	// Birr is paid from the payer's phone, not from here.
	pay := "/api/v1/invoices/" + invoiceID + "/pay"
	office.refusedSaying("Confirm your email", http.StatusForbidden, "POST", pay, fields{"provider": "telebirr"})
	office.confirmEmail()
	office.refusedSaying("from your phone", http.StatusBadRequest, "POST", pay, fields{"provider": "cbebirr"})

	// The payer cancels at the first checkout.
	payment, checkout := office.startPayment(invoiceID)
	if p := e.browser().visit(checkout); p.Status != http.StatusOK || !strings.Contains(p.Body, "10,350.00") || !strings.Contains(p.Body, number) {
		t.Errorf("the stand-in checkout: status %d", p.Status)
	}
	e.answer(checkout, "decline")
	if got := read[api.PaymentDetail](office, payment); got.Status.Code != "failed" || office.invoice(invoiceID).Status.Code != "open" {
		t.Fatalf("a declined payment: %+v", got)
	}

	// The second is answered by the provider's notification, checked first.
	payment, checkout = office.startPayment(invoiceID)
	reference := strings.TrimPrefix(checkout, "/dev/payments/")
	n := payments.Notification{Reference: reference, Status: payments.StatusPaid, Amount: 1035000}
	if code := e.notify("telebirr", n, "forged"); code != http.StatusUnauthorized {
		t.Errorf("an unsigned notification: status %d, want 401", code)
	}
	short := n
	short.Amount = 1000
	if code := e.notify("telebirr", short, e.sign("telebirr", short)); code != http.StatusBadRequest {
		t.Errorf("a notification for the wrong amount: status %d, want 400", code)
	}
	unknown := payments.Notification{Reference: "PAY-NOSUCHPAYMENT", Status: payments.StatusPaid, Amount: 1035000}
	if code := e.notify("telebirr", unknown, e.sign("telebirr", unknown)); code != http.StatusNotFound {
		t.Errorf("a notification for an unknown payment: status %d, want 404", code)
	}
	if err := e.svc.Billing.Settle(everyone, "cbebirr", n); err == nil {
		t.Error("another provider's report on the payment was accepted")
	}
	if st := scalar[string](t, `SELECT status FROM payments WHERE reference = $1`, reference); st != "pending" {
		t.Fatalf("refused notifications changed the payment to %s", st)
	}
	for range 2 {
		if code := e.notify("telebirr", n, e.sign("telebirr", n)); code != http.StatusOK {
			t.Fatalf("the provider's notification: status %d", code)
		}
	}
	if got := read[api.PaymentDetail](office, payment); got.Status.Code != "paid" {
		t.Errorf("a payment the provider reported: %+v", got)
	}
	e.received("email", office.email, "Receipt for invoice "+number)

	// The plan starts when the trial ends, with the plan's limits from now.
	bill := office.billing()
	if bill.Plan.Code != "business" || bill.Drivers.Allowed != 50 {
		t.Errorf("on %+v with %d driver places, want Business and 50", bill.Plan, bill.Drivers.Allowed)
	}
	if start, end := bill.Plan.PeriodStart, bill.Plan.PeriodEnd; start == nil || !start.Equal(*trialEnds) || end.Before(start.AddDate(0, 0, 27)) {
		t.Errorf("the first period is %v to %v, want a month from the trial's end, %v", start, end, trialEnds)
	}
	if inv := office.invoice(invoiceID); inv.Status.Code != "paid" || inv.PeriodStart == nil {
		t.Errorf("the invoice isn't paid, with its period: %+v", inv)
	}
	// Repeats and the payer answering again change nothing.
	e.answer(checkout, "approve")
	if c := scalar[int64](t, `SELECT COUNT(*) FROM payments WHERE invoice_id = $1 AND status = 'paid'`, invoiceID); c != 1 {
		t.Errorf("%d paid payments, want 1", c)
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM emails WHERE to_address = $1 AND purpose = 'receipt'`, office.email); c != 1 {
		t.Errorf("%d receipts, want 1", c)
	}
	office.refusedSaying("already paid", http.StatusConflict, "POST", pay, fields{"provider": "telebirr"})
}

// TestPayingByReference (FR-044): with CBE Birr the payer pays Kiflet's
// merchant ID from their phone, quoting the invoice's reference, and CBE
// Birr's servers call Kiflet to look the reference up, check the payment and
// confirm it. The stand-in page plays CBE Birr through the same handler.
// Money CBE Birr took is never turned away: paid twice or short, it is kept
// for a refund.
func TestPayingByReference(t *testing.T) {
	e := newEnv(t)
	office := e.company("Reference Freight")
	invoiceID := office.choose("starter", "monthly")
	office.confirmEmail()

	// The invoice says what to key in.
	inv := office.invoice(invoiceID)
	number, total, way := inv.Number, int64(inv.TotalSantim), inv.Pay.ByPhone[0]
	ref := service.PayReference(number)
	if way.MerchantId != cbeMerchant || way.Reference != ref || !strings.Contains(orEmpty(way.SimulatorUrl), "/dev/cbebirr?") {
		t.Errorf("how to pay by phone: %+v", way)
	}

	query := func(ref string) payments.CBEBirrBill {
		t.Helper()
		var bill payments.CBEBirrBill
		if code := e.cbe("/query", payments.CBEBirrQuery{BillRefNumber: ref, BusinessShortCode: cbeMerchant}, &bill, cbeUser, cbePassword); code != http.StatusOK {
			t.Fatalf("query %s: status %d", ref, code)
		}
		return bill
	}
	send := func(path string, tx payments.CBEBirrTransaction) string {
		t.Helper()
		var res payments.CBEBirrResult
		if code := e.cbe(path, tx, &res, cbeUser, cbePassword); code != http.StatusOK {
			t.Fatalf("%s %s: status %d", path, tx.TransID, code)
		}
		return res.ResultCode
	}

	// CBE Birr's servers must log in.
	if code := e.cbe("/query", payments.CBEBirrQuery{BillRefNumber: ref, BusinessShortCode: cbeMerchant}, nil, cbeUser, "wrong"); code != http.StatusUnauthorized {
		t.Errorf("a query with the wrong password: status %d, want 401", code)
	}
	if bill := query("202699999"); bill.ResultCode != payments.CBEBirrUnknownBill {
		t.Errorf("an unknown reference: %+v", bill)
	}
	if bill := query(number); bill.ResultCode != payments.CBEBirrOK || bill.Amount != payments.Decimal(total) {
		t.Errorf("the invoice number as the reference: %+v", bill)
	}

	// Short money is kept for a refund and doesn't pay the invoice.
	tx := payments.CBEBirrTransaction{
		TransType: "Pay Bill", TransID: "CBSHORT1", TransTime: time.Now().In(time.FixedZone("EAT", 3*3600)).Format("20060102150405"),
		TransAmount: "100.00", BusinessShortCode: cbeMerchant, BillRefNumber: ref, MSISDN: "251911223344",
	}
	if code := send("/validation", tx); code != payments.CBEBirrWrongAmount {
		t.Errorf("validating short money: result %s", code)
	}
	if code := send("/confirmation", tx); code != payments.CBEBirrOK {
		t.Errorf("confirming short money: result %s", code)
	}
	if !scalar[bool](t, `SELECT refund_due FROM payments WHERE provider_ref = 'CBSHORT1'`) ||
		scalar[string](t, `SELECT status FROM invoices WHERE id = $1`, invoiceID) != "open" {
		t.Error("short money should be flagged for a refund and leave the invoice open")
	}

	// The payer, on the page playing CBE Birr: the reference, then pay.
	payer := e.browser()
	form := url.Values{"merchant": {cbeMerchant}, "ref": {ref}, "phone": {office.phone}, "step": {"query"}}
	if p := payer.submit("/dev/cbebirr", form); p.Status != http.StatusOK || !strings.Contains(p.Body, "Pay ETB") || !strings.Contains(p.Body, number) {
		t.Fatalf("looking the reference up: status %d\n%s", p.Status, p.Body)
	}
	form.Set("step", "pay")
	if p := payer.submit("/dev/cbebirr", form); p.Status != http.StatusOK || !strings.Contains(p.Body, "<h1>Paid</h1>") {
		t.Fatalf("paying: status %d\n%s", p.Status, p.Body)
	}
	if st := scalar[string](t, `SELECT status FROM invoices WHERE id = $1`, invoiceID); st != "paid" {
		t.Fatalf("after paying by reference the invoice is %s", st)
	}
	e.received("email", office.email, "Receipt for invoice "+number)
	transID := scalar[string](t, `SELECT provider_ref FROM payments WHERE invoice_id = $1 AND NOT refund_due`, invoiceID)
	if !scalar[bool](t, `SELECT status = 'paid' AND provider = 'cbebirr' AND payer_phone = $2 FROM payments WHERE provider_ref = $1`, transID, office.phone) {
		t.Error("the payment isn't recorded as paid with CBE Birr from the payer's phone")
	}

	// CBE Birr confirming again records nothing more.
	tx.TransID, tx.TransAmount = transID, payments.Decimal(total)
	if code := send("/confirmation", tx); code != payments.CBEBirrOK {
		t.Errorf("a repeated confirmation: result %s", code)
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM payments WHERE invoice_id = $1`, invoiceID); c != 2 {
		t.Errorf("%d payments after a repeated confirmation, want 2", c)
	}

	// A paid invoice can't be paid again, but money CBE Birr took for it
	// anyway is kept, for a refund.
	if bill := query(ref); bill.ResultCode != payments.CBEBirrBillPaid {
		t.Errorf("querying a paid invoice: %+v", bill)
	}
	tx.TransID = "CB2NDPAYER"
	if code := send("/validation", tx); code != payments.CBEBirrBillPaid {
		t.Errorf("validating a payment for a paid invoice: result %s", code)
	}
	if code := send("/confirmation", tx); code != payments.CBEBirrOK {
		t.Errorf("confirming money for a paid invoice: result %s", code)
	}
	if !scalar[bool](t, `SELECT refund_due FROM payments WHERE provider_ref = 'CB2NDPAYER'`) {
		t.Error("money for a paid invoice isn't flagged for a refund")
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM emails WHERE to_address = $1 AND purpose = 'receipt'`, office.email); c != 1 {
		t.Errorf("%d receipts, want 1", c)
	}

	// The operator sends both back, and the company is told why.
	operator := e.operator()
	for _, id := range []string{"CBSHORT1", "CB2NDPAYER"} {
		payment := scalar[string](t, `SELECT id::text FROM payments WHERE provider_ref = $1`, id)
		operator.call(http.StatusOK, "POST", platformPath+"/payments/"+payment+"/refunded", fields{"reference": "RF-" + id}, nil)
	}
	if mail := e.received("email", office.email, "Refund of ETB 100.00"); !strings.Contains(mail.Body, "wasn't the ETB") {
		t.Errorf("the refund of short money doesn't say why: %q", mail.Body)
	}
}

// TestRenewalOverdueAndBankTransfer (FR-044): each period's invoice is
// issued when the last one ends. Unpaid a week after its due date, it makes
// the company read-only; a bank transfer recorded by the operator restores
// it, and the period starts again from the payment.
func TestRenewalOverdueAndBankTransfer(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	operator := e.operator()
	office := e.subscribed("Renewing Haulage", "starter", operator)
	tenant := office.tenant()

	exec(t, `UPDATE tenants SET period_start = NOW() - INTERVAL '1 month' - INTERVAL '1 minute', period_end = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenant)
	for range 2 {
		if err := e.svc.Billing.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM invoices WHERE tenant_id = $1 AND kind = 'renewal'`, tenant); c != 1 {
		t.Fatalf("%d renewal invoices, want 1", c)
	}
	renewal := scalar[string](t, `SELECT id::text FROM invoices WHERE tenant_id = $1 AND kind = 'renewal'`, tenant)
	number := scalar[string](t, `SELECT number FROM invoices WHERE id = $1`, renewal)
	if !scalar[bool](t, `SELECT i.period_start = t.period_start AND i.period_end = t.period_end AND t.period_end > NOW() + INTERVAL '27 days'
		FROM invoices i JOIN tenants t ON t.id = i.tenant_id WHERE i.id = $1`, renewal) {
		t.Error("the renewal should cover the next month, which has begun")
	}
	if total := scalar[int64](t, `SELECT total_santim FROM invoices WHERE id = $1`, renewal); total != 287500 {
		t.Errorf("the renewal is %d santim, want 287500", total)
	}
	e.received("email", office.email, "renews")
	standing := func(state string, readOnly bool) {
		t.Helper()
		if st := office.me().Standing; st.State != state || st.ReadOnly != readOnly || st.Invoice == nil || st.Invoice.Number != number {
			t.Errorf("the company's standing: %+v, want %s because of %s", st, state, number)
		}
	}
	standing("due", false)

	// Overdue: a reminder, and a warning, but nothing is blocked yet.
	exec(t, `UPDATE invoices SET due_at = NOW() - INTERVAL '1 day' WHERE id = $1`, renewal)
	if err := e.svc.Billing.Run(ctx); err != nil {
		t.Fatal(err)
	}
	e.received("email", office.email, "Invoice "+number+" is overdue")
	standing("past_due", false)
	driverID, _, _ := office.addDriver("Grace Driver")
	office.book("Addis Ababa", "Adama", driverID)

	// A week later the account is read-only.
	exec(t, `UPDATE invoices SET due_at = NOW() - INTERVAL '8 days' WHERE id = $1`, renewal)
	for range 2 {
		if err := e.svc.Billing.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	e.received("email", office.email, "Your account is read-only")
	if c := scalar[int64](t, `SELECT COUNT(*) FROM billing_notices WHERE tenant_id = $1`, tenant); c != 2 {
		t.Errorf("%d billing notices, want 2 (overdue, read-only)", c)
	}
	standing("read_only", true)
	office.refusedSaying(number, http.StatusPaymentRequired, "POST", "/api/v1/drivers", fields{"full_name": "Blocked Driver", "phone": phoneNumber()})
	if unpaid := read[api.PlatformBilling](operator, platformPath+"/billing").Unpaid; !slices.ContainsFunc(unpaid, func(r api.PlatformInvoiceRow) bool { return r.Invoice.Number == number }) {
		t.Errorf("the operator isn't shown the unpaid invoice: %+v", unpaid)
	}

	// A new plan waits for the debt; the billing cycle can still change.
	if why := offer(t, office.billing(), "business").Blocked; !strings.Contains(orEmpty(why), "Pay invoice "+number+" first") {
		t.Errorf("why a bigger plan can't be chosen: %q", orEmpty(why))
	}
	office.refusedSaying("Pay invoice "+number+" first", http.StatusConflict, "POST", planPath, fields{"plan": "business", "cycle": "monthly"})
	if msg := orEmpty(office.changePlan("starter", "annual").Message); !strings.Contains(msg, "billed annually") {
		t.Errorf("switching to annual billing with an unpaid invoice: %q", msg)
	}
	if next := office.billing().NextPeriod; next == nil || next.Cycle == nil || next.Cycle.Code != "annual" {
		t.Errorf("the switch to annual billing wasn't kept: %+v", next)
	}
	if msg := orEmpty(office.changePlan("starter", "monthly").Message); !strings.Contains(msg, "stay on the Starter plan") {
		t.Errorf("keeping things as they are: %q", msg)
	}

	// The transfer arrives; the operator records it.
	ref := fmt.Sprintf("ft %d", rand.IntN(1e9))
	operator.markPaid(renewal, ref)
	if got := scalar[string](t, `SELECT reference FROM payments WHERE invoice_id = $1`, renewal); got != "BANK-"+strings.ToUpper(strings.ReplaceAll(ref, " ", "")) {
		t.Errorf("the transfer is recorded as %q", got)
	}
	if !scalar[bool](t, `SELECT period_start > NOW() - INTERVAL '1 minute' FROM tenants WHERE id = $1`, tenant) {
		t.Error("a renewal paid after read-only began should start the period again from the payment")
	}
	e.received("email", office.email, "Receipt for invoice "+number)
	office.addDriver("Welcome Back Driver")
	if st := office.me().Standing; st.State != "active" || st.ReadOnly {
		t.Errorf("after paying: %+v", st)
	}
}

// TestRenewalAfterSuspension (FR-044): a company suspended past the end of
// its period isn't billed for the time it was suspended.
func TestRenewalAfterSuspension(t *testing.T) {
	e := newEnv(t)
	operator := e.operator()
	office := e.subscribed("Suspended Lines", "starter", operator)
	tenant := office.tenant()
	exec(t, `UPDATE tenants SET is_active = false, period_start = NOW() - INTERVAL '3 months', period_end = NOW() - INTERVAL '2 months' WHERE id = $1`, tenant)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM invoices WHERE tenant_id = $1 AND kind = 'renewal'`, tenant); c != 0 {
		t.Fatalf("a suspended company was invoiced")
	}
	operator.call(http.StatusOK, "POST", platformPath+"/companies/"+tenant+"/restore", nil, nil)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	if !scalar[bool](t, `SELECT period_start > NOW() - INTERVAL '1 minute' AND period_end > NOW() + INTERVAL '27 days' FROM invoices WHERE tenant_id = $1 AND kind = 'renewal'`, tenant) {
		t.Error("the period after a suspension should start when the company is back")
	}
}

// TestUpgradeIsProrated (FR-043, FR-044): moving up a plan costs the
// difference for what is left of the period, and applies once paid.
func TestUpgradeIsProrated(t *testing.T) {
	e := newEnv(t)
	operator := e.operator()
	office := e.subscribed("Growing Freight", "starter", operator)
	tenant := office.tenant()
	exec(t, `UPDATE tenants SET period_start = NOW() - INTERVAL '15 days', period_end = NOW() + INTERVAL '15 days' WHERE id = $1`, tenant)

	invoiceID := office.choose("business", "monthly")
	// Half of (9,000 − 2,500) birr, give or take the seconds the test takes.
	if sub := scalar[int64](t, `SELECT subtotal_santim FROM invoices WHERE id = $1 AND kind = 'upgrade'`, invoiceID); sub < 324900 || sub > 325000 {
		t.Errorf("the upgrade costs %d santim, want about 325000", sub)
	}
	if n := scalar[int32](t, `SELECT max_drivers FROM tenants WHERE id = $1`, tenant); n != 10 {
		t.Errorf("the upgrade applied before it was paid: %d driver places", n)
	}
	periodEnd := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant)

	operator.markPaid(invoiceID, fmt.Sprintf("UP%d", rand.IntN(1e9)))
	if plan, n := scalar[string](t, `SELECT plan FROM tenants WHERE id = $1`, tenant), scalar[int32](t, `SELECT max_drivers FROM tenants WHERE id = $1`, tenant); plan != "business" || n != 50 {
		t.Errorf("after paying the upgrade: plan %s with %d drivers", plan, n)
	}
	if got := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant); !got.Equal(periodEnd) {
		t.Errorf("an upgrade moved the end of the period from %s to %s", periodEnd, got)
	}
	office.refusedSaying("already on this plan", http.StatusBadRequest, "POST", planPath, fields{"plan": "business", "cycle": "monthly"})
}

// TestDowngradeWaitsForTheEndOfThePeriod (FR-043): a smaller plan starts
// when the paid period ends, and only if the active drivers fit in it.
func TestDowngradeWaitsForTheEndOfThePeriod(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	operator := e.operator()
	office := e.subscribed("Shrinking Fleet", "business", operator)
	tenant := office.tenant()
	var last string
	for i := range 11 {
		last, _, _ = office.addDriver(fmt.Sprintf("Driver %d", i+1))
	}

	active := func(yes bool) {
		t.Helper()
		office.call(http.StatusOK, "POST", "/api/v1/drivers/"+last+"/active", fields{"active": yes}, nil)
	}
	office.refusedSaying("Deactivate 1", http.StatusPaymentRequired, "POST", planPath, fields{"plan": "starter", "cycle": "monthly"})
	active(false)
	if msg := orEmpty(office.changePlan("starter", "monthly").Message); !strings.Contains(msg, "changes to Starter") {
		t.Fatalf("downgrading: %q", msg)
	}
	e.received("email", office.email, "Your plan changes on")
	if plan, pending := scalar[string](t, `SELECT plan FROM tenants WHERE id = $1`, tenant), scalar[string](t, `SELECT pending_plan FROM tenants WHERE id = $1`, tenant); plan != "business" || pending != "starter" {
		t.Errorf("after asking to downgrade: plan %s, pending %s", plan, pending)
	}

	// The driver comes back before the period ends: the change can't happen.
	active(true)
	endPeriod := func() {
		t.Helper()
		exec(t, `UPDATE tenants SET period_start = period_start - (period_end - NOW()) - INTERVAL '1 minute', period_end = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenant)
		if err := e.svc.Billing.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	endPeriod()
	e.received("email", office.email, "change to the Starter plan was cancelled")
	if plan := scalar[string](t, `SELECT plan || '/' || COALESCE(pending_plan, '') FROM tenants WHERE id = $1`, tenant); plan != "business/" {
		t.Errorf("after a downgrade that didn't fit: %s", plan)
	}
	renewal := scalar[string](t, `SELECT id::text FROM invoices WHERE tenant_id = $1 AND kind = 'renewal' ORDER BY issued_at DESC LIMIT 1`, tenant)
	if amount := scalar[int64](t, `SELECT subtotal_santim FROM invoices WHERE id = $1`, renewal); amount != 900000 {
		t.Errorf("the renewal is for %d santim, want Business's 900000", amount)
	}
	operator.markPaid(renewal, fmt.Sprintf("RN%d", rand.IntN(1e9)))

	active(false)
	office.changePlan("starter", "annual")
	endPeriod()
	if plan := scalar[string](t, `SELECT plan || '/' || billing_cycle || '/' || max_drivers FROM tenants WHERE id = $1`, tenant); plan != "starter/annual/10" {
		t.Errorf("after the period ended: %s, want starter/annual/10", plan)
	}
	if amount := scalar[int64](t, `SELECT subtotal_santim FROM invoices WHERE tenant_id = $1 AND kind = 'renewal' ORDER BY issued_at DESC LIMIT 1`, tenant); amount != 2500000 {
		t.Errorf("the renewal is for %d santim, want a Starter year's 2500000", amount)
	}
}

// TestTextOverageIsInvoiced (FR-044, FR-045): texts beyond the month's
// allowance are billed once the month is over, and the invoice keeps the
// counts.
func TestTextOverageIsInvoiced(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.subscribed("Chatty Couriers", "starter", e.operator())
	tenant := office.tenant()

	tz, _ := time.LoadLocation("Africa/Addis_Ababa")
	now := time.Now().In(tz)
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, tz)
	lastMonth := thisMonth.AddDate(0, -1, 0)
	exec(t, `UPDATE tenants SET subscribed_at = $2, sms_billed_month = $3 WHERE id = $1`, tenant, lastMonth.AddDate(0, -1, 0), lastMonth.Format("2006-01-02"))
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, sent_at)
		SELECT $1, 'outbound', '0911000000', 'Your shipment is on its way', 'customer_status', 'sent', $2::timestamptz + (n * INTERVAL '1 minute')
		FROM generate_series(1, 520) n`, tenant, lastMonth.Add(9*24*time.Hour))
	// Texts that failed, and this month's, aren't counted.
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, sent_at)
		SELECT $1, 'outbound', '0911000000', 'x', 'customer_status', s, $2::timestamptz FROM unnest(ARRAY['failed', 'sent']) s`, tenant, thisMonth.Add(time.Minute))

	for range 2 {
		if err := e.svc.Billing.BillUsage(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if c := scalar[int64](t, `SELECT COUNT(*) FROM invoices WHERE tenant_id = $1 AND kind = 'usage'`, tenant); c != 1 {
		t.Fatalf("%d usage invoices, want 1", c)
	}
	inv := scalar[string](t, `SELECT id::text FROM invoices WHERE tenant_id = $1 AND kind = 'usage'`, tenant)
	if sub, total := scalar[int64](t, `SELECT subtotal_santim FROM invoices WHERE id = $1`, inv), scalar[int64](t, `SELECT total_santim FROM invoices WHERE id = $1`, inv); sub != 1000 || total != 1150 {
		t.Errorf("20 extra texts cost %d santim, %d with VAT; want 1000 and 1150", sub, total)
	}
	if usage := scalar[string](t, `SELECT usage::text FROM invoices WHERE id = $1`, inv); !strings.Contains(usage, `"sent": 520`) || !strings.Contains(usage, `"extra": 20`) {
		t.Errorf("the invoice keeps %s", usage)
	}
	if got := scalar[time.Time](t, `SELECT sms_billed_month::timestamp FROM tenants WHERE id = $1`, tenant); got.Format("2006-01") != thisMonth.Format("2006-01") {
		t.Errorf("metering %s, want %s", got.Format("2006-01"), thisMonth.Format("2006-01"))
	}
	if tx := office.invoice(inv).Texts; tx == nil || tx.Sent != 520 || tx.Included != 500 || tx.Charged != 20 {
		t.Errorf("the invoice's texts: %+v", tx)
	}
}

// TestUsageAlerts (FR-045): the office hears once when 80% of its driver
// places or of the month's texts are used.
func TestUsageAlerts(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Busy Trial Logistics")
	tenant := office.tenant()
	for i := range 8 {
		office.addDriver(fmt.Sprintf("Driver %d", i+1))
	}
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, sent_at)
		SELECT $1, 'outbound', '0911000000', 'x', 'customer_status', 'sent', NOW() - INTERVAL '1 minute' FROM generate_series(1, 400)`, tenant)

	count := func(kind string) int64 {
		return scalar[int64](t, `SELECT COUNT(*) FROM alerts WHERE tenant_id = $1 AND alert_type = $2`, tenant, kind)
	}
	for range 2 {
		if err := e.svc.Billing.CheckUsage(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count("driver_limit_near") != 1 || count("sms_quota_near") != 1 {
		t.Fatalf("%d driver and %d text alerts, want one each", count("driver_limit_near"), count("sms_quota_near"))
	}
	exec(t, `UPDATE alerts SET acknowledged_at = NOW() WHERE tenant_id = $1`, tenant)
	if err := e.svc.Billing.CheckUsage(ctx); err != nil {
		t.Fatal(err)
	}
	if count("driver_limit_near") != 1 || count("sms_quota_near") != 1 {
		t.Errorf("dismissed usage alerts came back")
	}
	msg := scalar[string](t, `SELECT message FROM alerts WHERE tenant_id = $1 AND alert_type = 'driver_limit_near'`, tenant)
	if !strings.Contains(msg, "8 of the 10 driver places") {
		t.Errorf("driver alert says %q", msg)
	}
}

// TestTrialNotices (FR-043): a company hears three days and one day before
// its trial ends, and when it has, once each; the operator can extend it.
func TestTrialNotices(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	operator := e.operator()
	office := e.company("Deciding Transport")
	tenant := office.tenant()
	remind := func(trialEnds string) {
		t.Helper()
		exec(t, `UPDATE tenants SET trial_ends_at = NOW() + $2::interval WHERE id = $1`, tenant, trialEnds)
		for range 2 {
			if err := e.svc.Billing.Remind(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	notices := func() int64 {
		return scalar[int64](t, `SELECT COUNT(*) FROM emails WHERE to_address = $1 AND subject LIKE 'Your free trial%'`, office.email)
	}

	remind("2 days 20 hours")
	e.received("email", office.email, "Your free trial ends on")
	remind("20 hours")
	e.received("email", office.email, "Your free trial ends to")
	if st := office.me().Standing; st.State != "trialing" || st.DaysLeft != 1 {
		t.Errorf("on the trial's last day: %+v", st)
	}
	remind("-1 minute")
	e.received("email", office.email, "Your free trial has ended")
	if c := notices(); c != 3 {
		t.Errorf("%d trial emails, want 3", c)
	}

	operator.call(http.StatusOK, "POST", platformPath+"/companies/"+tenant+"/trial", fields{"days": 7}, nil)
	e.received("email", office.email, "Your free trial is extended")
	if !scalar[bool](t, `SELECT trial_ends_at BETWEEN NOW() + INTERVAL '6 days 23 hours' AND NOW() + INTERVAL '7 days 1 hour' FROM tenants WHERE id = $1`, tenant) {
		t.Error("an ended trial extended by 7 days should end 7 days from now")
	}
	office.book("Addis Ababa", "Adama", "")
}

// TestEnterpriseTerms (FR-043): Enterprise can be chosen once the operator
// has made the company an offer, at its price and limits.
func TestEnterpriseTerms(t *testing.T) {
	e := newEnv(t)
	operator := e.operator()
	office := e.company("Big Fleet PLC")
	tenant := office.tenant()
	office.endTrial()

	office.refusedSaying("Help page", http.StatusBadRequest, "POST", planPath, fields{"plan": "enterprise", "cycle": "monthly"})
	terms := platformPath + "/companies/" + tenant + "/offer"
	operator.call(http.StatusOK, "PUT", terms, fields{"monthly_santim": 3000000, "drivers": 120, "texts": 20000}, nil)
	e.received("email", office.email, "ETB 30,000.00 a month")

	invoiceID := office.choose("enterprise", "monthly")
	if sub := scalar[int64](t, `SELECT subtotal_santim FROM invoices WHERE id = $1`, invoiceID); sub != 3000000 {
		t.Errorf("the Enterprise invoice is for %d santim, want 3000000", sub)
	}
	operator.markPaid(invoiceID, fmt.Sprintf("ENT%d", rand.IntN(1e9)))
	if got := scalar[string](t, `SELECT plan || '/' || max_drivers || '/' || sms_quota FROM tenants WHERE id = $1`, tenant); got != "enterprise/120/20000" {
		t.Errorf("on Enterprise: %s", got)
	}
	operator.refusedSaying("is on Enterprise", http.StatusConflict, "DELETE", terms, nil)
}

// TestSignupWithAPaidPlan (FR-044, FR-048): a plan chosen at sign-up is
// invoiced at once, and can be paid once the email address is confirmed.
func TestSignupWithAPaidPlan(t *testing.T) {
	e := newEnv(t)
	b, phone := e.browser(), phoneNumber()
	b.call(http.StatusCreated, "POST", "/api/v1/signup", fields{
		"company": "Annual Express", "city": "Mekelle", "full_name": "Yared Haile", "email": fmt.Sprintf("annual%d@example.et", rand.IntN(1e9)),
		"phone": phone, "password": ownersPassword, "plan": "business", "cycle": "annual",
	}, nil)
	var in api.SignedIn
	b.callFrom("/signup", http.StatusCreated, "POST", "/api/v1/signup/verify", fields{"code": e.code(phone)}, &in)
	if in.InvoiceId == nil {
		t.Fatalf("after sign-up with a plan: %+v", in)
	}
	if inv := b.invoice(in.InvoiceId.String()); inv.Kind.Code != "subscription" || inv.Cycle.Code != "annual" || inv.SubtotalSantim != 9000000 || inv.Pay == nil || !inv.Pay.ConfirmEmail {
		t.Errorf("the sign-up invoice: %+v", inv)
	}
}

// TestPaymentForAPaidInvoiceIsRefunded (FR-044): money that arrives for an
// invoice already paid is kept on record and flagged until the operator has
// sent it back.
func TestPaymentForAPaidInvoiceIsRefunded(t *testing.T) {
	e := newEnv(t)
	office := e.company("Double Pay Transport")
	office.confirmEmail()
	invoiceID := office.choose("starter", "monthly")
	_, first := office.startPayment(invoiceID)
	second, again := office.startPayment(invoiceID)
	e.answer(first, "approve")
	e.answer(again, "approve")

	if p := read[api.PaymentDetail](office, second); p.Status.Code != "paid" || !p.RefundDue {
		t.Fatalf("the second payment isn't flagged for a refund: %+v", p)
	}
	id := strings.TrimPrefix(second, "/api/v1/payments/")
	e.operator().call(http.StatusOK, "POST", platformPath+"/payments/"+id+"/refunded", fields{"reference": "TB-REFUND-1"}, nil)
	e.received("email", office.email, "Refund of ETB 2,875.00")
	if p := read[api.PaymentDetail](office, second); p.Status.Code != "refunded" || p.RefundDue {
		t.Errorf("the payment isn't recorded as refunded: %+v", p)
	}
	if got := scalar[string](t, `SELECT refund_reference FROM payments WHERE id = $1`, id); got != "TB-REFUND-1" {
		t.Errorf("the refund's reference is %q", got)
	}
}

// ---------------------------------------------------------------------------
// Billing helpers
// ---------------------------------------------------------------------------

const planPath = billingPath + "/plan"

// subscribed signs up a company whose trial is over and which has paid for
// plan by bank transfer, so its first month has begun.
func (e *env) subscribed(name, plan string, operator *browser) *browser {
	e.t.Helper()
	b := e.company(name)
	b.endTrial()
	operator.markPaid(b.choose(plan, "monthly"), fmt.Sprintf("SUB%d", rand.IntN(1e9)))
	return b
}

// changePlan chooses a plan and says what came of it.
func (b *browser) changePlan(plan, cycle string) (out api.BillingChange) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", planPath, fields{"plan": plan, "cycle": cycle}, &out)
	return out
}

// renewal turns the plan's renewal off or on (cancel, resume) and returns
// what the company is told.
func (b *browser) renewal(action string) string {
	b.e.t.Helper()
	var out api.BillingChange
	b.call(http.StatusOK, "POST", billingPath+"/"+action, nil, &out)
	return orEmpty(out.Message)
}

// choose picks a plan that has to be paid for, and returns its invoice.
func (b *browser) choose(plan, cycle string) string {
	b.e.t.Helper()
	change := b.changePlan(plan, cycle)
	if change.Invoice == nil {
		b.e.t.Fatalf("choosing %s, billed %s, issued no invoice: %+v", plan, cycle, change)
	}
	return change.Invoice.Id.String()
}

// invoice is one of the company's invoices.
func (b *browser) invoice(id string) api.Invoice {
	b.e.t.Helper()
	return read[api.Invoice](b, "/api/v1/invoices/"+id)
}

// startPayment pays an invoice with telebirr. It returns the payment, and
// the stand-in checkout the payer is sent to.
func (b *browser) startPayment(invoiceID string) (payment, checkout string) {
	b.e.t.Helper()
	var started api.PaymentStarted
	b.call(http.StatusCreated, "POST", "/api/v1/invoices/"+invoiceID+"/pay", fields{"provider": "telebirr"}, &started)
	checkout, ok := strings.CutPrefix(started.CheckoutUrl, b.e.srv.URL)
	if !ok || !strings.HasPrefix(checkout, "/dev/payments/PAY-") {
		b.e.t.Fatalf("paying invoice %s sent the payer to %q", invoiceID, started.CheckoutUrl)
	}
	return "/api/v1/payments/" + started.PaymentId.String(), checkout
}

// answer pays or cancels at the stand-in checkout as the payer would, and
// returns where the checkout sent them back to.
func (e *env) answer(checkout, answer string) string {
	e.t.Helper()
	p := e.browser().submit(checkout, url.Values{"answer": {answer}})
	if p.Status != http.StatusSeeOther {
		e.t.Fatalf("answering %s: status %d\n%s", checkout, p.Status, p.Body)
	}
	return p.Location
}

// cbe makes one of CBE Birr's calls to Kiflet, logged in as user, decodes
// the answer into out, and returns the status.
func (e *env) cbe(path string, body, out any, user, pass string) int {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/callbacks/payments/cbebirr"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(user, pass)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			e.t.Fatalf("%s: %v", path, err)
		}
	}
	return res.StatusCode
}

// markPaid records a bank transfer for an invoice, as the operator does.
func (b *browser) markPaid(invoiceID, reference string) {
	b.e.t.Helper()
	b.call(http.StatusOK, "POST", platformPath+"/invoices/"+invoiceID+"/paid", fields{"reference": reference}, nil)
}

// sign signs a notification as the (simulated) provider does.
func (e *env) sign(provider string, n payments.Notification) string {
	e.t.Helper()
	p, ok := e.svc.Billing.Provider(provider)
	mock, isMock := p.(*payments.Mock)
	if !ok || !isMock {
		e.t.Fatalf("no stand-in provider %s", provider)
	}
	return mock.Sign(n)
}

// notify posts a provider's notification and returns the response status.
func (e *env) notify(provider string, n payments.Notification, signature string) int {
	e.t.Helper()
	res, err := http.PostForm(e.srv.URL+"/api/callbacks/payments/"+provider+"/notify", url.Values{
		"reference": {n.Reference}, "provider_ref": {n.ProviderRef}, "status": {n.Status},
		"amount": {strconv.FormatInt(n.Amount, 10)}, "signature": {signature},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// TestRenewalKeepsTheBillingDay (FR-044; L6): a company's billing day is
// kept and each renewal ends on it, not on whatever day the last period
// ended.
func TestRenewalKeepsTheBillingDay(t *testing.T) {
	e := newEnv(t)
	office := e.subscribed("Billing Day Haulage", "starter", e.operator())
	tenant := office.tenant()
	addis, _ := time.LoadLocation("Africa/Addis_Ababa")
	if day := scalar[int32](t, `SELECT billing_anchor_day FROM tenants WHERE id = $1`, tenant); day != int32(time.Now().In(addis).Day()) {
		t.Errorf("billing day %d, want today's", day)
	}

	// As if the company started on the 31st and this period ended early in
	// a short month.
	exec(t, `UPDATE tenants SET billing_anchor_day = 31, period_start = NOW() - INTERVAL '1 month', period_end = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenant)
	start := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	end := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant)
	if want := model.PeriodEnd(start.In(addis), model.CycleMonthly, 31); !end.Equal(want) {
		t.Errorf("renewed to %s, want %s", end.In(addis).Format("2 Jan 2006 15:04"), want.Format("2 Jan 2006 15:04"))
	}
	if day := scalar[int32](t, `SELECT billing_anchor_day FROM tenants WHERE id = $1`, tenant); day != 31 {
		t.Errorf("billing day %d after renewal, want 31", day)
	}
}

// TestCancelSubscription (FR-043; W5): a company admin turns off renewal.
// The plan runs to the end of the period, isn't renewed, and the account is
// then read-only until a plan is chosen again. Renewal can be turned back on
// while the period runs.
func TestCancelSubscription(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	op := e.operator()
	office := e.subscribed("Cancelling Haulage", "starter", op)
	tenant := office.tenant()

	if msg := office.renewal("cancel"); !strings.Contains(msg, "won't renew") {
		t.Errorf("cancelling: %q", msg)
	}
	e.received("email", office.email, "Your plan won't renew")
	office.refusedSaying("Turn renewal back on first", http.StatusConflict, "POST", planPath, fields{"plan": "business", "cycle": "monthly"})
	office.book("Addis Ababa", "Adama", "") // the period still runs

	if msg := office.renewal("resume"); !strings.Contains(msg, "renews on") {
		t.Errorf("resuming: %q", msg)
	}
	if scalar[bool](t, `SELECT renewal_cancelled_at IS NOT NULL FROM tenants WHERE id = $1`, tenant) {
		t.Fatal("renewal still off after resuming")
	}

	// Off again, and the period ends: no renewal, and the account is
	// read-only.
	office.renewal("cancel")
	exec(t, `UPDATE tenants SET period_end = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenant)
	if err := e.svc.Billing.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM invoices WHERE tenant_id = $1 AND kind = 'renewal'`, tenant); n != 0 {
		t.Errorf("%d renewal invoices after renewal was turned off", n)
	}
	if st := office.me().Standing; st.State != "ended" || !st.ReadOnly {
		t.Errorf("after the plan ended: %+v", st)
	}
	office.refusedSaying("subscription has ended", http.StatusPaymentRequired, "POST", shipmentsPath, booking())
	office.refusedSaying("has ended", http.StatusConflict, "POST", billingPath+"/resume", nil)

	// Choosing a plan starts a new subscription, renewing again.
	invoiceID := office.choose("starter", "monthly")
	if kind := scalar[string](t, `SELECT kind FROM invoices WHERE id = $1`, invoiceID); kind != "subscription" {
		t.Errorf("a %s invoice, want a subscription", kind)
	}
	op.markPaid(invoiceID, "RESTART1")
	if scalar[bool](t, `SELECT renewal_cancelled_at IS NOT NULL OR period_end <= NOW() FROM tenants WHERE id = $1`, tenant) {
		t.Error("the new subscription doesn't renew, or has no period")
	}
	office.book("Addis Ababa", "Adama", "")
}

// TestCancelWithRenewalUnpaid (FR-043, FR-044; W5): cancelling while the
// renewal invoice for a period already begun is unpaid cancels that invoice,
// and the plan ends with the last period paid for, so nothing is owed.
func TestCancelWithRenewalUnpaid(t *testing.T) {
	e := newEnv(t)
	office := e.subscribed("Lapsed Renewal Haulage", "starter", e.operator())
	tenant := office.tenant()
	exec(t, `UPDATE tenants SET period_end = NOW() - INTERVAL '1 minute' WHERE id = $1`, tenant)
	paidUntil := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	renewal := scalar[string](t, `SELECT number FROM invoices WHERE tenant_id = $1 AND kind = 'renewal' AND status = 'open'`, tenant)

	if msg := office.renewal("cancel"); !strings.Contains(msg, renewal+" is cancelled") {
		t.Errorf("cancelling: %q", msg)
	}
	if st := scalar[string](t, `SELECT status FROM invoices WHERE number = $1`, renewal); st != "void" {
		t.Errorf("the unpaid renewal is %s, want void", st)
	}
	if end := scalar[time.Time](t, `SELECT period_end FROM tenants WHERE id = $1`, tenant); !end.Equal(paidUntil) {
		t.Errorf("the plan ends %s, want %s, the end of the last paid period", end, paidUntil)
	}
	if st := office.me().Standing; st.State != "ended" || st.Invoice != nil {
		t.Errorf("after cancelling, the account should have ended, with nothing unpaid: %+v", st)
	}
	office.refusedSaying("read-only", http.StatusPaymentRequired, "POST", shipmentsPath, booking())
}
