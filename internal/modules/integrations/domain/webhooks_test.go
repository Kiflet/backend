package domain

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/modules/shipments"
)

func TestCheckEvents(t *testing.T) {
	got, err := CheckEvents([]string{Delivered, ShipmentCreated, Delivered})
	if err != nil || !slices.Equal(got, []string{ShipmentCreated, Delivered}) {
		t.Errorf("events %v, %v", got, err)
	}
	if want := []string{ShipmentCreated, StatusChanged, Delivered, IssueReported}; !slices.Equal(Events, want) {
		t.Errorf("choosing changed what there is to choose from: %v", Events)
	}
	for _, bad := range [][]string{nil, {}, {"shipment.lost"}, {Delivered, "shipment.lost"}, {Test}} {
		if _, err := CheckEvents(bad); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
}

func TestEventsOf(t *testing.T) {
	for name, c := range map[string]struct {
		change shipments.Change
		want   []string
	}{
		"booked":          {shipments.Change{Type: "created", To: "pending"}, []string{ShipmentCreated}},
		"on the road":     {shipments.Change{Type: "status_changed", From: "assigned", To: "in_transit"}, []string{StatusChanged}},
		"delivered":       {shipments.Change{Type: "status_changed", From: "arrived", To: "delivered"}, []string{StatusChanged, Delivered}},
		"a problem":       {shipments.Change{Type: "status_changed", From: "in_transit", To: "issue"}, []string{StatusChanged, IssueReported}},
		"the customer's":  {shipments.Change{Type: "customer_issue"}, []string{IssueReported}},
		"the same status": {shipments.Change{Type: "status_changed", From: "delayed", To: "delayed"}, nil},
		"said again":      {shipments.Change{Type: "status_updated", From: "delayed", To: "delayed"}, nil},
		"a conflict":      {shipments.Change{Type: "conflict", From: "delivered", To: "issue"}, nil},
		"a note":          {shipments.Change{Type: "note"}, nil},
		"assigned":        {shipments.Change{Type: "assigned", To: "assigned"}, nil},
	} {
		if got := EventsOf(c.change); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestNewSecret(t *testing.T) {
	secret := NewSecret()
	drawn, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(drawn) != 24 || !strings.HasPrefix(secret, "whsec_") || secret == NewSecret() {
		t.Errorf("secret %q, %v", secret, err)
	}
}
