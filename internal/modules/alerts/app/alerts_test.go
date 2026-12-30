package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
)

var broken = domain.Alert{
	TenantID: company, ShipmentID: loadID, DriverID: kebede, Type: domain.IssueReported, Severity: domain.Critical,
	Message: "Kebede reported a problem on KF-1: Accident",
}

func (p *played) raise(t *testing.T, a domain.Alert) error {
	t.Helper()
	return p.within(t.Context(), func(ctx context.Context, tx *database.Tx) error {
		err := p.alerts().Raise(ctx, tx, a)
		if len(p.told) != 0 {
			t.Error("the dashboards are told before it is so")
		}
		return err
	})
}

func TestRaise(t *testing.T) {
	p := newPlayed()
	p.finds["ListEmailCopies"] = []any{store.ListEmailCopiesRow{FullName: "Almaz Desta", Email: new("almaz@example.com")}}
	p.finds["ListTextCopies"] = []any{new("0911000001"), new("0911000002")}
	if err := p.raise(t, broken); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["CreateAlert"]; !reflect.DeepEqual(got, [][]any{{
		company, &loadID, &kebede, "issue_reported", "critical", broken.Message, (*uuid.UUID)(nil), (*string)(nil),
	}}) {
		t.Errorf("what is kept: %v", got)
	}
	for _, q := range []string{"ListEmailCopies", "ListTextCopies"} {
		if got := p.gave[q]; !reflect.DeepEqual(got, [][]any{{company, "issue_reported"}}) {
			t.Errorf("%s was asked for %v", q, got)
		}
	}
	page := "https://kiflet.example/app/shipments/" + loadID.String()
	if len(p.emails) != 1 || p.emails[0].TenantID != company || p.emails[0].To != "almaz@example.com" ||
		p.emails[0].Name != "Almaz Desta" || p.emails[0].Purpose != notify.EmailAlert ||
		p.emails[0].Subject != "Issue reported: "+broken.Message || p.emails[0].Paragraphs[1] != "Open it in Kiflet: "+page {
		t.Errorf("the emails: %+v", p.emails)
	}
	text := notify.Text{
		TenantID: company, ShipmentID: loadID, Phone: "0911000001", Purpose: notify.OfficeAlert,
		Body: "Issue reported: " + broken.Message + " " + page,
	}
	second := text
	second.Phone = "0911000002"
	if !slices.Equal(p.texts, []notify.Text{text, second}) {
		t.Errorf("the texts: %+v", p.texts)
	}
	if !reflect.DeepEqual(p.told, []live.Update{{Kind: live.Alert, Data: map[string]any{
		"id": raised.String(), "type": "issue_reported", "label": "Issue reported", "severity": "critical",
		"message": broken.Message, "shipment_id": loadID.String(),
	}}}) {
		t.Errorf("what the dashboards are told: %+v", p.told)
	}
}

// An alert about no load is told of without one.
func TestRaiseAboutNoLoad(t *testing.T) {
	p, truck := newPlayed(), uuid.New()
	a := domain.Alert{TenantID: company, VehicleID: truck, Type: domain.InsuranceDue, Severity: domain.Warning, Episode: "due/2027-01-01"}
	if err := p.raise(t, a); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["CreateAlert"][0]; got[1] != (*uuid.UUID)(nil) || got[2] != (*uuid.UUID)(nil) ||
		*got[6].(*uuid.UUID) != truck || *got[7].(*string) != "due/2027-01-01" {
		t.Errorf("what is kept: %v", got)
	}
	if data, _ := p.told[0].Data.(map[string]any); data["shipment_id"] != "" {
		t.Errorf("what the dashboards are told: %+v", p.told)
	}
	if slices.Contains(p.ran, "GetAlertRules") {
		t.Error("asked for a rule that such an alert has none of")
	}
}

// What is open already, or was told of before, is told to nobody again.
func TestRaiseTwice(t *testing.T) {
	p := newPlayed()
	delete(p.finds, "CreateAlert")
	if err := p.raise(t, broken); err != nil || !p.committed || len(p.told) != 0 || slices.Contains(p.ran, "ListEmailCopies") {
		t.Errorf("%v, after %v", err, p.ran)
	}
}

func TestRaiseByTheRules(t *testing.T) {
	rules := domain.DefaultRules
	rules.ProblemsOn = false
	for kind, want := range map[string]int{domain.IssueReported: 0, domain.DelayReported: 0, domain.LongStop: 1} {
		p, a := newPlayed(), broken
		p.ruledBy(rules)
		a.Type = kind
		if err := p.raise(t, a); err != nil || len(p.told) != want {
			t.Errorf("%s: told %d times, %v", kind, len(p.told), err)
		}
	}
}

// TestRaiseFails: when any step fails, so does the change, with the reason, and the
// dashboards aren't told.
func TestRaiseFails(t *testing.T) {
	for _, step := range []string{"GetAlertRules", "CreateAlert", "ListEmailCopies", "ListTextCopies"} {
		p := newPlayed()
		p.fails[step] = errDown
		if err := p.raise(t, broken); !errors.Is(err, errDown) || len(p.told) != 0 || p.ran[len(p.ran)-1] != step {
			t.Errorf("when %s fails: %v, after %v", step, err, p.ran)
		}
	}
}

func happened(c shipments.Change) events.Event {
	return events.Event{Type: "shipment." + c.Type, Payload: shipments.Changed{
		Shipment: shipments.Shipment{ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede}, Change: c, Actor: almaz,
	}}
}

func (p *played) follow(ctx context.Context, e events.Event) error {
	return p.within(ctx, func(ctx context.Context, tx *database.Tx) error { return p.alerts().Follow(ctx, tx, e) })
}

func TestFollow(t *testing.T) {
	for name, c := range map[string]struct {
		change shipments.Change
		held   int
		closed []string
		raised []string
	}{
		"a problem":              {shipments.Change{Type: "status_changed", To: "issue"}, 0, []string{"issue_reported"}, []string{"issue_reported"}},
		"on the road again":      {shipments.Change{Type: "status_changed", To: "in_transit"}, 0, []string{"delay_reported", "issue_reported"}, nil},
		"a customer's complaint": {shipments.Change{Type: "customer_issue"}, 0, nil, []string{"customer_reported_problem"}},
		"a note":                 {shipments.Change{Type: "note"}, 0, nil, nil},
		"the last delivery to review": {
			shipments.Change{Type: "pod_accepted"}, 0, []string{"delivered_without_pod", "delivery_held", "delivery_on_cancelled"}, nil,
		},
		"another one waits":            {shipments.Change{Type: "pod_accepted"}, 1, []string{"delivered_without_pod"}, nil},
		"dismissed, and another waits": {shipments.Change{Type: "pod_dismissed"}, 2, nil, nil},
	} {
		p := newPlayed()
		p.held = c.held
		if err := p.follow(t.Context(), happened(c.change)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		var closed []string
		if got := p.gave["AcknowledgeShipmentAlerts"]; len(got) == 1 && got[0][0] == company && *got[0][1].(*uuid.UUID) == loadID {
			closed, _ = got[0][2].([]string)
		}
		var kinds []string
		for _, a := range p.gave["CreateAlert"] {
			kinds = append(kinds, a[3].(string)) //nolint:errcheck // CreateAlertParams.AlertType
		}
		if !slices.Equal(closed, c.closed) || !slices.Equal(kinds, c.raised) {
			t.Errorf("%s closed %v and raised %v", name, closed, kinds)
		}
		if at := slices.Index(p.ran, "CreateAlert"); at >= 0 && slices.Contains(p.ran[at:], "AcknowledgeShipmentAlerts") {
			t.Errorf("%s: a new alert was closed with the old ones: %v", name, p.ran)
		}
	}
}

// A change whose alerts can't be closed or raised fails with the reason, not at its
// commit with one of Postgres's own, and asks nothing more of a transaction that is lost.
func TestFollowFails(t *testing.T) {
	for step, change := range map[string]shipments.Change{
		"AcknowledgeShipmentAlerts": {Type: "status_changed", To: "issue"},
		"CreateAlert":               {Type: "customer_issue"},
		"held":                      {Type: "pod_accepted"},
	} {
		p := newPlayed()
		p.fails[step] = errDown
		if err := p.follow(t.Context(), happened(change)); !errors.Is(err, errDown) || p.ran[len(p.ran)-1] != step {
			t.Errorf("when %s fails: %v, after %v", step, err, p.ran)
		}
	}
	p := newPlayed()
	if err := p.follow(t.Context(), events.Event{Type: "shipment.note", Payload: "a note"}); err == nil || len(p.ran) != 0 {
		t.Errorf("an event of another kind: %v, after %v", err, p.ran)
	}
}

func TestPapers(t *testing.T) {
	p := newPlayed()
	r := fleet.PaperReminder{TenantID: company, Paper: fleet.Licence, SubjectID: kebede}
	r.Message, r.Episode = "Kebede's licence runs out on Friday.", "due/2027-01-01"
	due := func(ctx context.Context, tx *database.Tx) error { return p.alerts().PaperDue(ctx, tx, r) }
	if err := p.within(t.Context(), due); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["AcknowledgePapersAlerts"]; !reflect.DeepEqual(got, [][]any{{
		company, "licence_due", &kebede, (*uuid.UUID)(nil), new("due/2027-01-01"),
	}}) {
		t.Errorf("closed: %v", got)
	}
	if got := p.gave["CreateAlert"]; len(got) != 1 || got[0][3] != "licence_due" || !slices.Equal(p.ran[:2], []string{"AcknowledgePapersAlerts", "CreateAlert"}) {
		t.Errorf("raised: %v", got)
	}

	truck := uuid.New()
	if err := p.alerts().PaperRenewed(t.Context(), p, company, fleet.Insurance, truck); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["AcknowledgePapersAlerts"][1]; !reflect.DeepEqual(got, []any{
		company, "insurance_due", (*uuid.UUID)(nil), &truck, (*string)(nil),
	}) {
		t.Errorf("closed once renewed: %v", got)
	}

	p = newPlayed()
	p.fails["AcknowledgePapersAlerts"] = errDown
	if err := p.within(t.Context(), due); !errors.Is(err, errDown) || slices.Contains(p.ran, "CreateAlert") {
		t.Errorf("when the old one can't be closed: %v, after %v", err, p.ran)
	}
}

func TestDriverBack(t *testing.T) {
	p := newPlayed()
	if err := p.alerts().DriverBack(t.Context(), kebede); err != nil ||
		!reflect.DeepEqual(p.gave["AcknowledgeDriverAlerts"], [][]any{{&kebede, "driver_offline"}}) {
		t.Errorf("closed %v, %v", p.gave, err)
	}
	p.fails["AcknowledgeDriverAlerts"] = errDown
	if err := p.alerts().DriverBack(t.Context(), kebede); !errors.Is(err, errDown) {
		t.Errorf("when it can't be: %v", err)
	}
}

// Once a day, by the day where the company is.
func TestTextsPaused(t *testing.T) {
	p := newPlayed()
	err := p.within(t.Context(), func(ctx context.Context, tx *database.Tx) error {
		return p.alerts().TextsPaused(ctx, tx, company, "No texts are left.")
	})
	if got := p.gave["CreateAlert"]; err != nil || got[0][3] != "sms_paused" || got[0][5] != "No texts are left." || *got[0][7].(*string) != "2026-12-30" {
		t.Errorf("raised %v, %v", got, err)
	}
}

func TestDeleteOld(t *testing.T) {
	p := newPlayed()
	if err := p.alerts().DeleteOld(t.Context()); err != nil ||
		!reflect.DeepEqual(p.gave["DeleteOldAlerts"], [][]any{{now.Add(-90 * 24 * time.Hour)}}) {
		t.Errorf("deleted before %v, %v", p.gave, err)
	}
	p.fails["DeleteOldAlerts"] = errDown
	if err := p.alerts().DeleteOld(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("when they can't be: %v", err)
	}
}
