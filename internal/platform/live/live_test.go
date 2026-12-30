package live

import (
	"bytes"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// sent is what each company's dashboards were sent.
type sent map[string][]string

func (s sent) BroadcastToTenant(tenantID string, message []byte) {
	s[tenantID] = append(s[tenantID], string(message))
}

func TestSend(t *testing.T) {
	company := uuid.New()
	for want, u := range map[string]Update{
		`{"data":{"id":"a"},"type":"shipment"}`:                  {Kind: Shipment, Data: map[string]string{"id": "a"}},
		`{"data":{"id":"a"},"roles":["admin"],"type":"payment"}`: {Kind: Payment, Data: map[string]string{"id": "a"}, Roles: []string{"admin"}},
	} {
		to, log := sent{}, new(bytes.Buffer)
		New(to, slog.New(slog.NewTextHandler(log, nil))).Send(t.Context(), company, u)
		if got := to[company.String()]; len(to) != 1 || len(got) != 1 || got[0] != want || log.Len() != 0 {
			t.Errorf("sent %v, want %s; logged %q", to, want, log)
		}
	}
	// One that can't be written is only said in the log.
	to, log := sent{}, new(bytes.Buffer)
	New(to, slog.New(slog.NewTextHandler(log, nil))).Send(t.Context(), company, Update{Kind: Alert, Data: math.NaN()})
	if len(to) != 0 || !strings.Contains(log.String(), "type=alert") {
		t.Errorf("sent %v, logged %q", to, log)
	}
}
