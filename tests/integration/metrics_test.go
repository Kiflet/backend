//go:build integration

package integration

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const metricsToken = "integration-metrics-token"

// TestMetrics (operations): /metrics answers only with its token, and counts
// requests by route pattern, driver app changes and texts, with no IDs in
// the labels.
func TestMetrics(t *testing.T) {
	e := newEnv(t)
	office := e.company("Metric Movers")
	driverID, phone, pin := office.addDriver("Abebe Kebede")
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	office.get("/app/shipments/" + id)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}
	e.received("sms", phone, "")

	scrape := func(auth string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/metrics", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	for _, auth := range []string{"", "Bearer wrong"} {
		if status, _ := scrape(auth); status != http.StatusNotFound {
			t.Errorf("/metrics with %q: status %d, want 404", auth, status)
		}
	}
	status, body := scrape("Bearer " + metricsToken)
	if status != http.StatusOK {
		t.Fatalf("/metrics: status %d", status)
	}
	for _, want := range []string{
		`kiflet_http_requests_total{method="GET",route="/app/shipments/{id}",status="200"}`,
		`kiflet_http_request_duration_seconds_bucket{method="POST",route="/api/v1/driver/sync"`,
		`kiflet_sync_changes_total{kind="status",result="applied"}`,
		`kiflet_messages_total{channel="sms",provider="mock",result="sent"}`,
		`kiflet_websocket_connections`,
		`go_goroutines`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics is missing %s", want)
		}
	}
	if strings.Contains(body, id) {
		t.Error("a shipment ID made its way into the metrics")
	}

	// What the alerts on the database and the backups read. The backup is
	// recorded as scripts/backup.sh records it.
	exec(t, `INSERT INTO job_runs (name, started_at, duration_ms, last_ok_at) VALUES ('backup', now(), 1, to_timestamp(1798000000))
		ON CONFLICT (name) DO UPDATE SET last_ok_at = EXCLUDED.last_ok_at`)
	if err := e.svc.Jobs.RunJob(context.Background(), "outbox_requeue"); err != nil {
		t.Fatal(err)
	}
	_, body = scrape("Bearer " + metricsToken)
	if !strings.Contains(body, "kiflet_backup_last_success_timestamp_seconds 1.798e+09\n") {
		t.Error("/metrics doesn't say when the last backup finished")
	}
	// One database, and no address of a copy: none is missing.
	if !strings.Contains(body, "kiflet_database_copies_missing 0\n") {
		t.Error("/metrics misses a copy of the database that nothing says there is")
	}
	for _, name := range []string{"kiflet_database_connections_ratio", "kiflet_database_pool_used_ratio"} {
		m := regexp.MustCompile(`(?m)^` + name + ` (\S+)$`).FindStringSubmatch(body)
		if m == nil {
			t.Errorf("/metrics is missing %s", name)
			continue
		}
		if v, err := strconv.ParseFloat(m[1], 64); err != nil || v < 0 || v > 1 || (v == 0 && name == "kiflet_database_connections_ratio") {
			t.Errorf("%s is %s, want a share", name, m[1])
		}
	}
}
