//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDeployLeavesNoGap (operations): scripts/deploy.sh replaces every
// instance while people use the app, and none of their requests fails:
// what they read and what they send, on connections kept open.
func TestDeployLeavesNoGap(t *testing.T) {
	before := strings.Fields(compose(t, "ps", "--quiet", "app", "worker"))

	// Answered by the app itself, and not counted by its limits: everyone
	// here shares an address, and so do the tests that come after.
	asks := []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/readyz", "", http.StatusOK},
		{"GET", "/static/app.css", "", http.StatusOK},
		// Something sent, which Caddy may not send twice: only a connection
		// that was refused lets it try another instance.
		{"POST", "/readyz", `{"note":"` + strings.Repeat("x", 20_000) + `"}`, http.StatusMethodNotAllowed},
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var (
		clients sync.WaitGroup
		mu      sync.Mutex
		sent    int
		slowest time.Duration
		wrong   []string
	)
	for i := range 24 {
		clients.Go(func() {
			// A phone of its own: its connection, and its address.
			c := newClient(nil)
			c.Transport = transport.Clone()
			for n := i; ctx.Err() == nil; n++ {
				ask := asks[n%len(asks)]
				req, _ := http.NewRequest(ask.method, appURL+ask.path, bytes.NewReader([]byte(ask.body)))
				if ask.body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				from := time.Now()
				res, err := c.Do(req)
				took, got := time.Since(from), ""
				if err != nil {
					got = err.Error()
				} else {
					b, rerr := io.ReadAll(res.Body)
					res.Body.Close()
					if rerr != nil {
						got = "an answer cut short: " + rerr.Error()
					} else if res.StatusCode != ask.want {
						got = fmt.Sprintf("%d, want %d: %.80q", res.StatusCode, ask.want, b)
					}
				}
				mu.Lock()
				sent++
				slowest = max(slowest, took)
				if got != "" {
					wrong = append(wrong, fmt.Sprintf("%s %s %s: %s", from.Format("15:04:05.000"), ask.method, ask.path, got))
				}
				mu.Unlock()
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
	script(t, "deploy.sh", nil)
	time.Sleep(time.Second)
	stop()
	clients.Wait()

	t.Logf("%d requests while it deployed, the slowest in %s", sent, slowest.Round(time.Millisecond))
	if len(wrong) > 0 {
		t.Errorf("%d of %d requests failed:\n%s", len(wrong), sent, strings.Join(wrong[:min(len(wrong), 20)], "\n"))
	}
	if sent < 1000 {
		t.Errorf("only %d requests: too few to say anything", sent)
	}
	after := strings.Fields(compose(t, "ps", "--quiet", "app", "worker"))
	if len(after) != len(before) {
		t.Errorf("%d instances after, %d before", len(after), len(before))
	}
	for _, id := range after {
		if slices.Contains(before, id) {
			t.Errorf("instance %.12s wasn't replaced", id)
		}
	}
}
