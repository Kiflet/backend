//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"

	alertsdomain "github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// TestAlertsAPI (FR-033): the alerts page through the API: its tabs and
// filters, resolving, when the company is alerted and who gets a copy.
func TestAlertsAPI(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Alerts API"), e.company("Other Alerts API")
	desk := office.dispatcher()
	add := func(kind, severity, message string) string {
		return scalar[string](t, `INSERT INTO alerts (tenant_id, alert_type, severity, message) VALUES ($1, $2, $3, $4) RETURNING id::text`, office.tenant(), kind, severity, message)
	}
	late, quiet := add("eta_exceeded", "warning", "Late for Adama"), add("driver_offline", "critical", "Quiet since noon")
	list := func(b *browser, query string) (out api.AlertList) {
		t.Helper()
		b.call(http.StatusOK, "GET", "/api/v1/alerts"+query, nil, &out)
		return out
	}

	l := list(desk, "")
	if len(l.Alerts) != 2 || l.Total != 2 || countOf(l.Tabs, "open") != 2 || countOf(l.Tabs, "resolved") != 0 || countOf(l.Tabs, "all") != 2 || len(l.Types) != len(alertsdomain.Types) || l.Severities[0].Code != "critical" {
		t.Errorf("the open alerts: %+v", l)
	}
	if l := list(desk, "?type=driver_offline"); len(l.Alerts) != 1 || l.Alerts[0].Id.String() != quiet || countOf(l.Tabs, "all") != 1 {
		t.Errorf("one type: %+v", l)
	}
	if l := list(desk, "?severity=warning&per_page=1"); len(l.Alerts) != 1 || l.Alerts[0].Id.String() != late || l.PerPage != 1 {
		t.Errorf("one severity: %+v", l)
	}
	for _, query := range []string{"?tab=lost", "?type=lost", "?severity=lost"} {
		desk.refused(query, http.StatusBadRequest, "validation_error", "GET", "/api/v1/alerts"+query, nil, nil)
	}

	desk.call(http.StatusOK, "POST", "/api/v1/alerts/"+late+"/resolve", map[string]any{"note": "Rang the driver"}, nil)
	if l := list(desk, "?tab=resolved"); len(l.Alerts) != 1 || l.Alerts[0].Resolved == nil || l.Alerts[0].Resolved.Note != "Rang the driver" || orEmpty(l.Alerts[0].Resolved.By) != "Dawit Bekele" || len(l.Alerts[0].Actions) != 0 || countOf(l.Tabs, "open") != 1 {
		t.Errorf("resolved today: %+v", l)
	}
	other.refused("another company's alert", http.StatusNotFound, "not_found", "POST", "/api/v1/alerts/"+quiet+"/resolve", nil, map[string]any{})
	desk.refused("a note too long", http.StatusBadRequest, "validation_error", "POST", "/api/v1/alerts/"+quiet+"/resolve", nil, map[string]any{"note": strings.Repeat("a", 301)})
	desk.call(http.StatusOK, "POST", "/api/v1/alerts/read", nil, nil)
	if n := scalar[int64](t, `SELECT count(*) FROM users WHERE tenant_id = $1 AND alerts_seen_at IS NOT NULL`, office.tenant()); n != 1 {
		t.Errorf("%d people have seen the alerts", n)
	}

	// When the company is alerted. One that never changed its rules has the
	// first version of them all the same.
	const rulesPath = "/api/v1/alert-rules"
	var rules api.AlertRules
	_, h := desk.api("GET", rulesPath, nil, nil, &rules)
	if !rules.LateOn || rules.OfflineMinutes != 240 || len(rules.Limits) != 4 || len(rules.Actions) != 0 {
		t.Errorf("the rules a company starts with, to a dispatcher: %+v", rules)
	}
	first := h.Get("ETag")
	change := map[string]any{
		"problems_on": true, "late_on": true, "late_minutes": 30, "offline_on": false, "offline_minutes": 240,
		"stop_on": true, "stop_minutes": 45, "route_on": true, "route_km": 20,
	}
	desk.refused("a dispatcher", http.StatusForbidden, "forbidden", "PUT", rulesPath, nil, change)
	if status, h := office.api("PUT", rulesPath, map[string]string{"If-Match": first}, change, &rules); status != http.StatusOK || rules.LateMinutes != 30 || rules.OfflineOn || h.Get("ETag") == first || !slices.Equal(rules.Actions, []string{"edit"}) {
		t.Errorf("changing the rules: %d, %+v", status, rules)
	}
	office.refused("rules someone changed since", http.StatusPreconditionFailed, "version_mismatch", "PUT", rulesPath, map[string]string{"If-Match": first}, change)
	change["stop_minutes"] = 5
	if f := office.refused("a stop too short", http.StatusBadRequest, "validation_error", "PUT", rulesPath, nil, change); f.Error.Fields["stop_minutes"] == "" {
		t.Errorf("a stop too short names %v", f.Error.Fields)
	}

	// Who gets a copy.
	const whoPath = "/api/v1/alert-recipients"
	var who api.AlertRecipients
	office.call(http.StatusOK, "GET", whoPath, nil, &who)
	at := slices.IndexFunc(who.People, func(p api.AlertRecipient) bool { return p.Name == "Dawit Bekele" })
	if len(who.People) != 2 || at < 0 || len(who.Choices) != 3 {
		t.Fatalf("who gets alerts: %+v", who)
	}
	dawit := who.People[at].Id
	office.call(http.StatusOK, "PUT", whoPath, map[string]any{"people": []any{map[string]any{"id": dawit, "emails": "problems"}}}, &who)
	if p := who.People[at]; p.Emails.Code != "problems" || p.Texts.Code != "none" {
		t.Errorf("after choosing: %+v", p)
	}
	exec(t, `UPDATE users SET phone = NULL WHERE id = $1`, dawit.String())
	if f := office.refused("texts to someone with no phone", http.StatusBadRequest, "validation_error", "PUT", whoPath, nil, map[string]any{"people": []any{map[string]any{"id": dawit, "texts": "all"}}}); f.Error.Fields["texts"] == "" {
		t.Errorf("no phone names %v", f.Error.Fields)
	}
	other.refused("another company's people", http.StatusNotFound, "not_found", "PUT", whoPath, nil, map[string]any{"people": []any{map[string]any{"id": dawit, "emails": "all"}}})
	desk.refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", whoPath, nil, nil)
}

// TestSettingsAPI (FR-037): the company's settings through the API, with
// every text its customers get, in both languages.
func TestSettingsAPI(t *testing.T) {
	const path = "/api/v1/settings"
	e := newEnv(t)
	office := e.company("Settings API")
	var got api.CompanySettings
	_, h := office.api("GET", path, nil, nil, &got)
	first := h.Get("ETag")
	if got.Name != "Settings API" || !got.SmsOnCreated || len(got.Languages) != 2 || len(got.Previews) != 12 || len(got.Towns) == 0 || got.KeptDays == 0 || got.Plan.Label == "" {
		t.Errorf("the settings: %+v", got)
	}
	for _, p := range got.Previews {
		if !strings.Contains(p.Body, "Settings API") || p.Parts < 1 || p.Characters < 40 || strings.Contains(p.Body, "%!") || p.Text.Label == "" {
			t.Errorf("the %s text in %s: %+v", p.Text.Code, p.Language, p)
		}
	}

	status, h := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"tin": "0012345678", "sms_on_created": false, "customer_language": "am"}, &got)
	if status != http.StatusOK || orEmpty(got.Tin) != "0012345678" || got.SmsOnCreated || !got.SmsOnDispatched || got.CustomerLanguage != "am" || got.Name != "Settings API" || h.Get("ETag") == first {
		t.Errorf("after a change of three: %d, %+v", status, got)
	}
	var stale struct{ Current api.CompanySettings }
	if status, _ := office.api("PATCH", path, map[string]string{"If-Match": first}, map[string]any{"name": "Lost"}, &stale); status != http.StatusPreconditionFailed || orEmpty(stale.Current.Tin) != "0012345678" {
		t.Errorf("a change from an old version: %d, %+v", status, stale.Current)
	}
	office.call(http.StatusOK, "PATCH", path, map[string]any{"tin": ""}, &got)
	if got.Tin != nil {
		t.Errorf("the TIN stays: %v", *got.Tin)
	}
	for field, v := range map[string]any{"tin": "12", "region_city": "Atlantis", "max_active_per_driver": 0, "customer_language": "fr", "contact_phone": "12"} {
		if f := office.refused(field, http.StatusBadRequest, "validation_error", "PATCH", path, nil, map[string]any{field: v}); f.Error.Fields[field] == "" {
			t.Errorf("a wrong %s names %v", field, f.Error.Fields)
		}
	}
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
}

// TestExportAPI (FR-041): the company's data as one ZIP, for its admins,
// and in the audit log.
func TestExportAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Export API")
	_, tracking := office.book("Addis Ababa", "Adama", "")
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/export", nil)
	res, err := office.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body bytes.Buffer
	if _, err := body.ReadFrom(res.Body); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(body.Bytes()), int64(body.Len()))
	if err != nil || res.Header.Get("Content-Type") != "application/zip" || !strings.Contains(res.Header.Get("Content-Disposition"), "export-api-data-") {
		t.Fatalf("the export: %d %v, %v", res.StatusCode, res.Header, err)
	}
	f, err := zr.Open("shipments.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var rows bytes.Buffer
	if _, err := rows.ReadFrom(f); err != nil || !strings.Contains(rows.String(), tracking) {
		t.Errorf("shipments.csv has no %s: %v", tracking, err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'data_exported'`, office.tenant()); n != 1 {
		t.Errorf("%d exports in the audit log", n)
	}
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "POST", "/api/v1/export", nil, nil)
}

// TestAPIKeysAPI (FR-046): making a key, which is shown once, using it and
// revoking it.
func TestAPIKeysAPI(t *testing.T) {
	const path = "/api/v1/api-keys"
	e := newEnv(t)
	office, other := e.company("Keys API"), e.company("Other Keys API")
	key := newKey()
	var made, again api.ApiKeyMade
	if status, _ := office.api("POST", path, key, map[string]any{"name": "Our ERP"}, &made); status != http.StatusCreated || made.Secret == nil || !strings.HasPrefix(*made.Secret, made.ApiKey.Prefix) {
		t.Fatalf("making a key: %d, %+v", status, made)
	}
	if _, h := office.api("POST", path, key, map[string]any{"name": "Our ERP"}, &again); h.Get("Idempotent-Replayed") != "true" || again.Secret != nil || again.ApiKey.Id != made.ApiKey.Id {
		t.Errorf("a replay: %+v", again)
	}
	use := func() int {
		req, _ := http.NewRequest("GET", e.srv.URL+shipmentsPath, nil)
		req.Header.Set("Authorization", "Bearer "+*made.Secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if status := use(); status != http.StatusOK {
		t.Errorf("the key: %d", status)
	}
	var keys api.ApiKeys
	office.call(http.StatusOK, "GET", path, nil, &keys)
	if len(keys.Keys) != 1 || keys.Keys[0].LastUsedAt == nil || !slices.Equal(keys.Keys[0].Actions, []string{"revoke"}) || keys.Most != 10 || !strings.HasSuffix(keys.BaseUrl, "/api/v1") {
		t.Errorf("the keys: %+v", keys)
	}
	revoke := path + "/" + made.ApiKey.Id.String() + "/revoke"
	other.refused("another company", http.StatusNotFound, "not_found", "POST", revoke, nil, nil)
	office.call(http.StatusOK, "POST", revoke, nil, nil)
	if status := use(); status != http.StatusUnauthorized {
		t.Errorf("the key once revoked: %d", status)
	}
	office.refused("a key with no name", http.StatusBadRequest, "validation_error", "POST", path, nil, map[string]any{"name": " "})
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
}

// TestWebhooksAPI (FR-047): a webhook from adding it to removing it, with
// what it was sent and how that went.
func TestWebhooksAPI(t *testing.T) {
	const path = "/api/v1/webhooks"
	e := newEnv(t, privateWebhooks)
	rc := newReceiver(t)
	office, other := e.company("Webhooks API"), e.company("Other Webhooks API")

	office.refused("an address that isn't one", http.StatusBadRequest, "validation_error", "POST", path, nil, map[string]any{"url": "nowhere", "events": []string{"shipment.created"}})
	var hooked api.Webhook
	status, h := office.api("POST", path, newKey(), map[string]any{"url": rc.srv.URL, "events": []string{"shipment.created"}}, &hooked)
	if status != http.StatusCreated || !hooked.Active || len(hooked.Events) != 1 || hooked.Events[0].Label != "A shipment is booked" || !slices.Contains(hooked.Actions, "pause") {
		t.Fatalf("adding a webhook: %d, %+v", status, hooked)
	}
	first, one := h.Get("ETag"), path+"/"+hooked.Id.String()
	var secret, rolled api.WebhookSecret
	office.call(http.StatusOK, "GET", one+"/secret", nil, &secret)

	id, _ := office.book("Addis Ababa", "Adama", "")
	rc.next("shipment.created").verify(t, secret.Secret)
	office.call(http.StatusOK, "POST", one+"/secret", nil, &rolled)
	office.call(http.StatusOK, "POST", one+"/test", nil, nil)
	rc.next("test").verify(t, rolled.Secret)

	sent := func() (out api.WebhookDeliveries) {
		t.Helper()
		office.call(http.StatusOK, "GET", one+"/deliveries", nil, &out)
		return out
	}
	var d api.WebhookDeliveries
	waitFor(t, "both messages delivered", func() bool {
		d = sent()
		return len(d.Deliveries) == 2 && d.Deliveries[0].Status.Code == "delivered" && d.Deliveries[1].Status.Code == "delivered"
	})
	if test, booked := d.Deliveries[0], d.Deliveries[1]; test.Event.Label != "A test" || test.Shipment != nil || booked.Shipment == nil || booked.Shipment.Id.String() != id || booked.Payload["type"] != "shipment.created" ||
		booked.ResponseStatus == nil || *booked.ResponseStatus != http.StatusOK || !slices.Equal(booked.Actions, []string{"resend"}) || d.More {
		t.Errorf("what it was sent: %+v", d)
	}
	resend := one + "/deliveries/" + d.Deliveries[1].Id.String() + "/resend"
	office.call(http.StatusOK, "POST", resend, nil, nil)
	rc.next("shipment.created")

	// Paused, its messages wait.
	office.call(http.StatusOK, "POST", one+"/pause", nil, nil)
	office.book("Adama", "Mojo", "")
	if d := sent().Deliveries[0]; d.Status.Code != "paused" || len(d.Actions) != 0 {
		t.Errorf("a message to a paused webhook: %+v", d)
	}
	rc.quiet()
	office.call(http.StatusOK, "POST", one+"/resume", nil, nil)
	rc.next("shipment.created")

	var changed api.Webhook
	status, h = office.api("PATCH", one, nil, map[string]any{"events": []string{"shipment.delivered"}}, &changed)
	if status != http.StatusOK || changed.Url != rc.srv.URL || changed.Events[0].Code != "shipment.delivered" || h.Get("ETag") == first {
		t.Errorf("changing its events: %d, %+v", status, changed)
	}
	office.refused("a change from an old version", http.StatusPreconditionFailed, "version_mismatch", "PATCH", one, map[string]string{"If-Match": first}, map[string]any{"events": []string{"shipment.created"}})

	for _, call := range [][2]string{{"GET", one}, {"GET", one + "/secret"}, {"POST", one + "/secret"}, {"POST", one + "/test"}, {"POST", one + "/pause"}, {"GET", one + "/deliveries"}, {"POST", resend}, {"DELETE", one}} {
		other.refused("another company", http.StatusNotFound, "not_found", call[0], call[1], nil, nil)
	}
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
	office.call(http.StatusOK, "DELETE", one, nil, nil)
	var all api.Webhooks
	office.call(http.StatusOK, "GET", path, nil, &all)
	if len(all.Webhooks) != 0 || len(all.Events) != 4 || all.Most != 5 {
		t.Errorf("once removed: %+v", all)
	}
}

// TestSMSLogAPI (FR-030): every text sent and received, without what
// should not be read there, and a text played as if from a driver's phone.
func TestSMSLogAPI(t *testing.T) {
	const path = "/api/v1/sms"
	e := newEnv(t)
	office := e.company("Texts API")
	driver, driverPhone, _ := office.addDriver("Texting Driver")
	id, tracking := office.book("Addis Ababa", "Adama", driver)

	var played api.SmsSimulated
	office.call(http.StatusOK, "POST", path+"/simulate", map[string]any{"from": driverPhone, "body": "1"}, &played)
	if played.Outcome != "recorded" || played.Reply == nil {
		t.Errorf("a driver's report: %+v", played)
	}
	if got := scalar[string](t, `SELECT status FROM shipments WHERE id = $1`, id); got != "in_transit" {
		t.Errorf("the load is %s", got)
	}
	var log api.SmsLog
	office.call(http.StatusOK, "GET", path, nil, &log)
	if log.Total != len(log.Messages) || !log.CanSimulate || len(log.ReportCodes) != 5 || log.ReportCodes[0].Label != "Departed" {
		t.Errorf("the log: %+v", log)
	}
	var in, hidden, about bool
	for _, m := range log.Messages {
		if strings.Contains(m.Phone, driverPhone) {
			t.Errorf("a whole phone number: %s", m.Phone)
		}
		in = in || m.Incoming && orEmpty(m.Body) == "1" && m.Status.Label == "Received"
		hidden = hidden || !m.Incoming && m.Body == nil // the driver's PIN
		about = about || m.Shipment != nil && m.Shipment.TrackingNumber == tracking
	}
	if !in || !hidden || !about {
		t.Errorf("received %t, hidden %t, about the load %t: %+v", in, hidden, about, log.Messages)
	}
	var none api.SmsLog
	e.company("Other Texts API").call(http.StatusOK, "GET", path, nil, &none)
	if slices.ContainsFunc(none.Messages, func(m api.SmsMessage) bool { return m.Incoming || m.Shipment != nil }) {
		t.Errorf("another company sees %+v", none.Messages)
	}
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", path, nil, nil)
}
