//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify/store"
)

// TestTextsOfAnotherCompany (FR-037): each of the notify module's queries that
// is about one company's texts, asked by another, finds none. The connection is
// one that sees every company's rows, so that it is the query that keeps them
// apart, and not only the wall in the database. The queries for the queue are
// every company's on purpose.
func TestTextsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Texts"), e.company("Asked Texts")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	shipment, tracking := theirs.book("Addis Ababa", "Adama", "")
	exec(t, `DELETE FROM sms_messages WHERE tenant_id = $1`, them)
	exec(t, `INSERT INTO sms_messages (tenant_id, shipment_id, direction, phone, body, purpose, status, segments, sent_at)
		VALUES ($1, $2, 'outbound', '0911000001', 'On its way', 'customer_update', 'sent', 3, NOW())`, them, shipment)

	ctx, q, since := t.Context(), store.New(pool), time.Now().Add(-time.Hour)
	for _, c := range []struct {
		who          string
		company      uuid.UUID
		texts, parts int64
	}{{"another company", us, 0, 0}, {"their own", them, 1, 3}} {
		rows, err := q.ListTexts(ctx, store.ListTextsParams{TenantID: &c.company, Most: 10})
		if err != nil || int64(len(rows)) != c.texts {
			t.Errorf("%s lists %d texts, %v; want %d", c.who, len(rows), err, c.texts)
		}
		if len(rows) == 1 && (rows[0].TrackingNumber == nil || *rows[0].TrackingNumber != tracking) {
			t.Errorf("%s: the text is about %v, want %s", c.who, rows[0].TrackingNumber, tracking)
		}
		if n, err := q.CountTexts(ctx, &c.company); err != nil || n != c.texts {
			t.Errorf("%s counts %d texts, %v; want %d", c.who, n, err, c.texts)
		}
		if n, err := q.CountPartsSince(ctx, store.CountPartsSinceParams{TenantID: &c.company, Since: since}); err != nil || n != c.parts {
			t.Errorf("%s counts %d parts, %v; want %d", c.who, n, err, c.parts)
		}
		sent, err := q.CountPartsSentSince(ctx, store.CountPartsSentSinceParams{TenantID: &c.company, Since: &since})
		if err != nil || sent != c.parts {
			t.Errorf("%s counts %d parts sent, %v; want %d", c.who, sent, err, c.parts)
		}
	}
}
