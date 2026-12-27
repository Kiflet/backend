//go:build integration

package integration

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kiflet/backend/internal/service"
)

// witness watches an app's connections and notes as which company's work each
// named query ran: "" for every company's.
type witness struct {
	mu   sync.Mutex
	as   map[*pgx.Conn]string           // the company a connection is confined to
	seen map[string]map[string]struct{} // by query, the companies
}

var (
	queryNameRe = regexp.MustCompile(`^-- name: (\w+) `)
	beginAsRe   = regexp.MustCompile(`SET LOCAL kiflet\.company = '([0-9a-f-]+)'`)
)

// watched gives the app a pool of its own, which w watches.
func (w *witness) watched(t *testing.T) func(*setup) {
	return func(s *setup) {
		w.as = map[*pgx.Conn]string{}
		w.forget()
		cfg := s.pool.Config()
		cfg.ConnConfig.Tracer = w
		p, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		s.pool = p
	}
}

func (w *witness) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = map[string]map[string]struct{}{}
}

// note follows a statement: one that confines the connection, or lets it go,
// or a query of the app's.
func (w *witness) note(conn *pgx.Conn, sql string, args []any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch lower := strings.ToLower(sql); {
	case strings.HasPrefix(lower, "begin"):
		w.as[conn] = ""
		if m := beginAsRe.FindStringSubmatch(sql); m != nil {
			w.as[conn] = m[1]
		}
	case lower == "commit", lower == "rollback":
		delete(w.as, conn)
	case strings.Contains(sql, "set_config('kiflet.company'"):
		w.as[conn], _ = args[1].(string)
	default:
		if m := queryNameRe.FindStringSubmatch(sql); m != nil {
			if w.seen[m[1]] == nil {
				w.seen[m[1]] = map[string]struct{}{}
			}
			w.seen[m[1]][w.as[conn]] = struct{}{}
		}
	}
}

func (w *witness) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	w.note(conn, d.SQL, d.Args)
	return ctx
}

func (w *witness) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (w *witness) TraceBatchStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		w.note(conn, q.SQL, q.Arguments)
	}
	if conn.PgConn().TxStatus() == 'I' { // a transaction of its own, over with it
		w.mu.Lock()
		delete(w.as, conn)
		w.mu.Unlock()
	}
	return ctx
}

func (w *witness) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (w *witness) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// confined checks that each query ran as the work of these companies, and
// never as every company's.
func (w *witness) confined(t *testing.T, what string, companies []string, queries ...string) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, q := range queries {
		as := w.seen[q]
		if _, every := as[""]; every {
			t.Errorf("%s: %s ran as every company's work", what, q)
		}
		for _, c := range companies {
			if _, ok := as[c]; !ok {
				t.Errorf("%s: %s didn't run as the work of %s (%v)", what, q, c, slices.Collect(maps.Keys(as)))
			}
		}
	}
	w.seen = map[string]map[string]struct{}{}
}

// TestBackgroundWorkIsWalledOff (FR-005): work done with no one asking, for
// many companies in turn, is each company's own from the moment it is known
// whose it is: where a webhook goes and what signs it, what a push tells a
// driver, a payment and what it pays for, renewals and reminders, and alerts.
func TestBackgroundWorkIsWalledOff(t *testing.T) {
	w := &witness{}
	e := newEnv(t, privateWebhooks, w.watched(t))
	office, second := e.company("Walled Freight"), e.company("Next Door Freight")
	ours, theirs := office.tenant(), second.tenant()
	driverID, phone, pin := office.addDriver("Hana Girma")
	neighbour, _, _ := second.addDriver("Dawit Alemu")

	rc := newReceiver(t)
	hook := office.mustPost("/app/settings/webhooks", url.Values{"url": {rc.srv.URL}, "events": {service.WebhookDelivered}}).Location
	w.forget()
	office.mustPost(hook+"/test", nil)
	rc.next(service.WebhookTest)
	waitFor(t, "the webhook recorded as delivered", func() bool {
		return scalar[int64](t, `SELECT count(*) FROM webhook_deliveries WHERE tenant_id = $1 AND status = 'delivered'`, ours) == 1
	})
	w.confined(t, "a webhook", []string{ours}, "GetWebhookTarget", "MarkWebhookDelivered")

	token := pushToken()
	if st := e.signIn(phone, pin).pushTo(token); st != http.StatusOK {
		t.Fatalf("register: status %d", st)
	}
	w.forget()
	load, tracking := office.book("Addis Ababa", "Adama", driverID)
	e.received("push", token, "New load "+tracking[len(tracking)-4:])
	w.confined(t, "a push", []string{ours}, "GetUserByID", "GetShipmentByID")

	office.confirmEmail()
	exec(t, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, ours)
	_, checkout := office.startPayment(office.choose("starter", "monthly"))
	w.forget()
	e.answer(checkout, "approve")
	w.confined(t, "a payment", []string{ours}, "LockInvoice", "SaveSubscription", "MarkInvoicePaid", "ListBillingContacts")

	exec(t, `UPDATE tenants SET period_start = NOW() - INTERVAL '1 month' - INTERVAL '1 minute', period_end = NOW() - INTERVAL '1 minute',
		sms_billed_month = date_trunc('month', NOW() - INTERVAL '2 months') WHERE id = $1`, ours)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	w.confined(t, "a renewal", []string{ours}, "SaveSubscription", "CreateInvoice", "SetSMSBilledMonth")
	exec(t, `UPDATE invoices SET due_at = NOW() - INTERVAL '1 day' WHERE tenant_id = $1 AND kind = 'renewal'`, ours)
	if err := e.svc.Billing.Run(everyone); err != nil {
		t.Fatal(err)
	}
	w.confined(t, "a reminder", []string{ours}, "AddBillingNotice", "ListBillingContacts")

	// Two companies' alerts, raised in one transaction.
	next, _ := second.book("Addis Ababa", "Mekelle", neighbour)
	exec(t, `UPDATE shipments SET status = 'in_transit', estimated_delivery = NOW() - INTERVAL '1 hour' WHERE id = ANY($1::uuid[])`, []string{load, next})
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE + 10 WHERE id = $1`, driverID)
	w.forget()
	if err := e.svc.Jobs.CheckETAs(everyone); err != nil {
		t.Fatal(err)
	}
	w.confined(t, "late loads", []string{ours, theirs}, "CreateAlert", "ListAlertEmailRecipients")
	if err := e.svc.Jobs.CheckPapers(everyone); err != nil {
		t.Fatal(err)
	}
	w.confined(t, "a licence running out", []string{ours}, "AcknowledgePapersAlerts", "CreateAlert")
	for id, tenant := range map[string]string{load: ours, next: theirs} {
		if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND tenant_id = $2 AND alert_type = 'eta_exceeded'`, id, tenant); n != 1 {
			t.Errorf("%d alerts for a late load, want 1", n)
		}
	}
}
