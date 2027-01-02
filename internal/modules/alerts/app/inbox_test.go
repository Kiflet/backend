package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestPage(t *testing.T) {
	p, truck := newPlayed(), uuid.New()
	p.finds["CountAlerts"] = []any{int64(7)}
	p.finds["ListAlerts"] = []any{
		store.ListAlertsRow{
			ID: raised, AlertType: "issue_reported", Severity: "critical", Message: "An accident", CreatedAt: now,
			ShipmentID: &loadID, TrackingNumber: new("KF-1"), DestinationCity: new("Adama"),
			CustomerName: new("Sara"), CustomerPhone: new("0911000001"),
			DriverID: &kebede, DriverName: new("Kebede"), DriverPhone: new("0911000002"),
		},
		store.ListAlertsRow{
			ID: raised, AlertType: "insurance_due", VehicleID: &truck, VehiclePlate: new("AA 3-12345"),
			AcknowledgedAt: &now, ResolvedByName: new("Almaz"), ResolutionNote: new("Renewed"),
		},
		store.ListAlertsRow{ID: raised, AlertType: "sms_paused", AcknowledgedAt: &now},
	}
	got, err := p.inbox().Page(t.Context(), company, Asked{
		Tab: domain.TabResolved, Type: "issue_reported", Severity: "critical", Number: 3, Length: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.Listed{
		{
			ID: raised, Type: "issue_reported", Severity: "critical", Message: "An accident", At: now,
			Load: &domain.Load{
				ID: loadID, TrackingNumber: "KF-1", Destination: new("Adama"),
				Customer: domain.Customer{Name: "Sara", Phone: "0911000001"},
			},
			Driver: &domain.Driver{ID: kebede, Name: "Kebede", Phone: new("0911000002")},
		},
		{
			ID: raised, Type: "insurance_due", Vehicle: &domain.Vehicle{ID: truck, Plate: "AA 3-12345"},
			Resolved: &domain.Resolution{At: now, By: new("Almaz"), Note: "Renewed"},
		},
		{ID: raised, Type: "sms_paused", Resolved: &domain.Resolution{At: now}},
	}; !reflect.DeepEqual(got.Alerts, want) {
		t.Errorf("the alerts: %+v", got.Alerts)
	}
	if want := map[domain.Tab]int{domain.TabOpen: 7, domain.TabResolved: 7, domain.TabAll: 7}; !reflect.DeepEqual(got.Counts, want) {
		t.Errorf("the tabs' counts: %v", got.Counts)
	}

	// Each tab is counted with what was asked for, and today began at midnight in Addis Ababa.
	kind, only, today := new("issue_reported"), []string{"critical"}, new(time.Date(2026, 12, 30, 0, 0, 0, 0, addis))
	counted := map[bool]int{}
	for _, a := range p.gave["CountAlerts"] {
		if a[0] != company || !reflect.DeepEqual(a[2:4], []any{only, kind}) {
			t.Errorf("counted %v", a)
		}
		if since, _ := a[4].(*time.Time); since != nil && !since.Equal(*today) {
			t.Errorf("those resolved since %v", since)
		} else if since != nil {
			counted[true]++
		}
	}
	if len(p.gave["CountAlerts"]) != 3 || counted[true] != 1 {
		t.Errorf("counted %v", p.gave["CountAlerts"])
	}
	if got := p.gave["ListAlerts"][0]; got[0] != company || !reflect.DeepEqual(got[len(got)-2:], []any{int32(40), int32(20)}) {
		t.Errorf("listed %v", got)
	}

	for _, step := range []string{"CountAlerts", "ListAlerts"} {
		p.fails = map[string]error{step: errDown}
		if _, err := p.inbox().Page(t.Context(), company, Asked{Tab: domain.TabOpen, Number: 1, Length: 20}); !errors.Is(err, errDown) {
			t.Errorf("a page, when %s fails: %v", step, err)
		}
		if _, _, err := p.inbox().Open(t.Context(), company, 5); !errors.Is(err, errDown) {
			t.Errorf("the open ones, when %s fails: %v", step, err)
		}
	}
}

func TestOpen(t *testing.T) {
	p := newPlayed()
	p.finds["CountAlerts"], p.finds["ListAlerts"] = []any{int64(12)}, []any{store.ListAlertsRow{ID: raised}}
	got, n, err := p.inbox().Open(t.Context(), company, 5)
	if err != nil || n != 12 || len(got) != 1 || got[0].ID != raised {
		t.Errorf("%v of %d, %v", got, n, err)
	}
	if of := p.gave["CountAlerts"][0]; !reflect.DeepEqual(of, []any{company, true, []string{}, (*string)(nil), (*time.Time)(nil)}) {
		t.Errorf("counted %v", of)
	}
}

func TestUnread(t *testing.T) {
	p := newPlayed()
	p.finds["CountUnreadAlerts"] = []any{int64(3)}
	n, err := p.inbox().Unread(t.Context(), company, almaz.UserID)
	if err != nil || n != 3 || !reflect.DeepEqual(p.gave["CountUnreadAlerts"], [][]any{{company, almaz.UserID}}) {
		t.Errorf("%d, %v, of %v", n, err, p.gave)
	}
	if err := p.inbox().MarkSeen(t.Context(), almaz); err != nil ||
		!reflect.DeepEqual(p.gave["MarkAlertsSeen"], [][]any{{almaz.UserID, company}}) {
		t.Errorf("seen: %v, of %v", err, p.gave)
	}
	p.fails = map[string]error{"CountUnreadAlerts": errDown, "MarkAlertsSeen": errDown}
	if _, err := p.inbox().Unread(t.Context(), company, almaz.UserID); !errors.Is(err, errDown) {
		t.Errorf("when they can't be counted: %v", err)
	}
	if err := p.inbox().MarkSeen(t.Context(), almaz); !errors.Is(err, errDown) {
		t.Errorf("when they can't be marked: %v", err)
	}
}

func TestResolve(t *testing.T) {
	p := newPlayed()
	p.changes["AcknowledgeAlert"] = 1
	longest := strings.Repeat("ሀ", 300)
	if err := p.inbox().Resolve(t.Context(), almaz, raised, " "+longest+"\n"); err != nil ||
		!reflect.DeepEqual(p.gave["AcknowledgeAlert"], [][]any{{raised, company, &almaz.UserID, &longest}}) {
		t.Errorf("%v, of %v", err, p.gave)
	}
	if err := p.inbox().Resolve(t.Context(), almaz, raised, "  "); err != nil || p.gave["AcknowledgeAlert"][1][3] != (*string)(nil) {
		t.Errorf("without a note: %v, of %v", err, p.gave)
	}

	p = newPlayed()
	err := p.inbox().Resolve(t.Context(), almaz, raised, longest+"ሀ")
	if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Field != "note" || len(p.ran) != 0 {
		t.Errorf("a longer note: %v", err)
	}
	err = p.inbox().Resolve(t.Context(), almaz, raised, "")
	if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Kind != apperror.KindNotFound {
		t.Errorf("one there isn't: %v", err)
	}
	p.fails["AcknowledgeAlert"] = errDown
	if err := p.inbox().Resolve(t.Context(), almaz, raised, ""); !errors.Is(err, errDown) {
		t.Errorf("when it can't be: %v", err)
	}
}
