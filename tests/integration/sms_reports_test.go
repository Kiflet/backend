//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestDeliveryReportBeforeTheTextIsSaved (FR-037): a gateway may report on a
// text before the sender has saved the gateway's message ID. The report is
// kept, and saving the text applies it, rather than the report being lost.
func TestDeliveryReportBeforeTheTextIsSaved(t *testing.T) {
	e := newEnv(t)
	office := e.company("Early Report Freight")
	report := func(id, status string) {
		t.Helper()
		if err := e.reportText(id, status); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM sms_early_reports WHERE provider = 'mock' AND provider_message_id = 'mock-early-1'`)
	}

	report("mock-early-1", "delivered")
	if n := kept(); n != 1 {
		t.Fatalf("a report naming no text yet: %d kept, want 1", n)
	}

	// The text is saved after the report looked for it, and before the
	// report looked again...
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, provider, provider_message_id, sent_at)
		SELECT id, 'outbound', '+251911000001', 'Hello', 'test', 'sent', 'mock', 'mock-early-1', NOW()
		FROM tenants WHERE name = $1`, "Early Report Freight")
	// ...so the next text the sender saves applies it.
	office.addDriver("Abebe Bikila")
	within(t, 10*time.Second, "the kept report applied", func() bool {
		return scalar[string](t, `SELECT COALESCE(delivery, '') FROM sms_messages WHERE provider_message_id = 'mock-early-1'`) == "delivered"
	})
	if n := kept(); n != 0 {
		t.Errorf("%d reports still kept after being applied", n)
	}

	// A report on a text already saved isn't kept, and delivered stays
	// final.
	report("mock-early-1", "failed")
	if n := kept(); n != 0 {
		t.Errorf("a late failure on a saved text was kept")
	}
	if got := scalar[string](t, `SELECT delivery FROM sms_messages WHERE provider_message_id = 'mock-early-1'`); got != "delivered" {
		t.Errorf("after a late failure the text is %q", got)
	}
}

// TestDeliveryReportWhileTheTextIsSaved (FR-037): a text saved between the
// two looks a report takes for it, the one that updates it and the one that
// decides whether to keep the report, still gets the report.
func TestDeliveryReportWhileTheTextIsSaved(t *testing.T) {
	e := newEnv(t)
	e.company("Close Report Freight")
	ctx := context.Background()

	// With the kept reports locked, the report has looked for its text and
	// found none, and waits to look again.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE sms_early_reports IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	reported := make(chan error, 1)
	go func() { reported <- e.reportText("mock-close-1", "undelivered") }()
	within(t, 10*time.Second, "the report waiting", func() bool {
		return scalar[bool](t, `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE database = (SELECT oid FROM pg_database WHERE datname = current_database())
			  AND relation = 'sms_early_reports'::regclass AND NOT granted)`)
	})

	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status, provider, provider_message_id, sent_at)
		SELECT id, 'outbound', '+251911000002', 'Hello', 'test', 'sent', 'mock', 'mock-close-1', NOW()
		FROM tenants WHERE name = $1`, "Close Report Freight")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-reported; err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, `SELECT COALESCE(delivery, 'nothing') FROM sms_messages WHERE provider_message_id = 'mock-close-1'`); got != "undelivered" {
		t.Errorf("the text's report says %s, want undelivered", got)
	}
}

// reportText is the gateway's report on a text.
func (e *env) reportText(id, status string) error {
	body, err := json.Marshal(map[string]string{"message_id": id, "status": status, "done_at": time.Now().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	res, err := http.Post(e.srv.URL+"/api/callbacks/sms/status", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("delivery report %s %s: status %d", id, status, res.StatusCode)
	}
	return nil
}
