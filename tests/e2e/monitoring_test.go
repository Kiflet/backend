//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// TestMonitoring (operations): Prometheus scrapes the app over the internal
// network with its token, and Grafana shows it. Each figure is read through
// Grafana's Prometheus data source, as its dashboard reads them. Every alert
// rule evaluates, those on RabbitMQ's queues included.
func TestMonitoring(t *testing.T) {
	var health struct {
		Database string `json:"database"`
	}
	if code := grafana(t, "/api/health", &health); code != http.StatusOK || health.Database != "ok" {
		t.Fatalf("Grafana's health: status %d, database %q", code, health.Database)
	}

	// The app is up as Prometheus sees it, and the figures are the app's:
	// the requests it served, the texts it sent and the jobs it ran. Each
	// query comes to one number: staging runs two instances, and up has a
	// series for each, so every one of them must be up.
	for _, q := range []string{
		`min(up{job="kiflet"})`,
		`sum(kiflet_http_requests_total{job="kiflet"})`,
		`sum(kiflet_messages_total{job="kiflet",channel="sms",result="sent"})`,
		`count(kiflet_job_last_success_timestamp_seconds{job="kiflet"})`,
		`ceil(max(kiflet_database_connections_ratio))`,
		`count(rabbitmq_detailed_queue_messages_ready{queue="tracking.ingest.dead"})`,
	} {
		within(t, 90*time.Second, "Prometheus to have "+q, func() bool { return query(t, q) >= 1 })
	}

	var dash struct {
		Dashboard struct {
			Title  string            `json:"title"`
			Panels []json.RawMessage `json:"panels"`
		} `json:"dashboard"`
	}
	if code := grafana(t, "/api/dashboards/uid/kiflet-overview", &dash); code != http.StatusOK || dash.Dashboard.Title != "Kiflet" || len(dash.Dashboard.Panels) == 0 {
		t.Errorf("the Kiflet dashboard: status %d, %q with %d panels", code, dash.Dashboard.Title, len(dash.Dashboard.Panels))
	}

	// A rule Grafana can't evaluate never fires.
	var rules struct {
		Data struct {
			Groups []struct {
				Rules []struct {
					Name      string `json:"name"`
					Health    string `json:"health"`
					LastError string `json:"lastError"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"data"`
	}
	within(t, 3*time.Minute, "Grafana to have evaluated every alert rule", func() bool {
		if code := grafana(t, "/api/prometheus/grafana/api/v1/rules", &rules); code != http.StatusOK {
			return false
		}
		n := 0
		for _, g := range rules.Data.Groups {
			for _, r := range g.Rules {
				if r.Health == "" || r.Health == "unknown" {
					return false
				}
				n++
			}
		}
		return n > 0
	})
	for _, g := range rules.Data.Groups {
		for _, r := range g.Rules {
			if r.Health == "error" || r.LastError != "" {
				t.Errorf("the alert %q can't be evaluated: %s", r.Name, r.LastError)
			}
		}
	}
}

// TestTraces (operations): a request, what it asked of the database and the
// text it caused are one trace, though a worker in another container sent the
// text. Grafana shows it. Nobody outside can say which trace a request is
// part of.
func TestTraces(t *testing.T) {
	claimed := fmt.Sprintf("%016x%016x", rand.Uint64(), rand.Uint64()|1)
	began := time.Now().UnixNano()
	outsider := newBrowser(t)
	outsider.header = http.Header{"Traceparent": {"00-" + claimed + "-00f067aa0ba902b7-01"}}
	if p := outsider.get("/login"); p.Status != http.StatusOK {
		t.Fatalf("the sign-in page: status %d", p.Status)
	}
	signUp(t, "Traced Transport")

	var found struct {
		Traces []struct {
			Start string `json:"startTimeUnixNano"`
		} `json:"traces"`
	}
	for _, q := range []string{
		// The outsider's, which has arrived by the time it is looked for below.
		`{ name = "GET /login" }`,
		`{ name = "POST /signup" } >> { name =~ "query .+" }`,
		`{ name = "POST /signup" } >> { name = "handle notify.code" } >> { name = "send a text" }`,
	} {
		within(t, 90*time.Second, "Tempo to have "+q, func() bool {
			found.Traces = nil
			code := grafana(t, "/api/datasources/proxy/uid/tempo/api/search?limit=20&q="+url.QueryEscape(q+" with (most_recent=true)"), &found)
			for _, trace := range found.Traces {
				// Not one of an earlier run's.
				if at, _ := strconv.ParseInt(trace.Start, 10, 64); at >= began {
					return code == http.StatusOK
				}
			}
			return false
		})
	}
	var trace json.RawMessage
	if code := grafana(t, "/api/datasources/proxy/uid/tempo/api/traces/"+claimed, &trace); code != http.StatusNotFound {
		t.Errorf("the trace an outsider named: status %d, want none", code)
	}
}

// grafana calls Grafana's API as its administrator.
func grafana(t *testing.T, path string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, grafanaURL+path, nil)
	req.SetBasicAuth(grafanaUser, grafanaPass)
	res := send(t, newClient(nil), req)
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("Grafana %s: %v", path, err)
		}
	}
	return res.StatusCode
}

// query asks Prometheus, through Grafana, for one number; -1 if it has none,
// or more than one (a query over several instances must aggregate them).
func query(t *testing.T, q string) float64 {
	t.Helper()
	var res struct {
		Data struct {
			Result []struct {
				Value [2]any `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if code := grafana(t, "/api/datasources/proxy/uid/prometheus/api/v1/query?query="+url.QueryEscape(q), &res); code != http.StatusOK || len(res.Data.Result) != 1 {
		return -1
	}
	s, _ := res.Data.Result[0].Value[1].(string)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return -1
	}
	return v
}
