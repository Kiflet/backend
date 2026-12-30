package app

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/messaging/domain"
	"github.com/kiflet/backend/internal/modules/messaging/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// Two drivers with loads: one's app is on, and the other never used it.
var (
	lively = store.ListDriversOnTheRoadRow{
		ID: uuid.New(), FullName: "Abebe Kebede", Phone: new("0911000001"), LastSyncAt: new(now.Add(-time.Minute)), Shipments: 2,
	}
	silent = store.ListDriversOnTheRoadRow{ID: uuid.New(), FullName: "Sara Tesfaye", Phone: new("0911000002"), Shipments: 1}
)

func TestSend(t *testing.T) {
	p := onTheRoadNow(lively, silent)
	sent, err := p.broadcasts().Send(t.Context(), almaz, " Wait at Modjo. ")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Sent{ID: message, Body: "Wait at Modjo.", Sender: "Almaz", At: now, Drivers: 2, Texted: 1}
	if sent != want || !p.committed {
		t.Errorf("sent %+v, want %+v", sent, want)
	}
	if kept := p.gave["CreateBroadcast"]; !reflect.DeepEqual(kept, [][]any{{almaz.TenantID, "Wait at Modjo.", &almaz.UserID, "Almaz"}}) {
		t.Errorf("what is kept: %v", kept)
	}
	if to := p.gave["AddBroadcastRecipient"]; !reflect.DeepEqual(to, [][]any{
		{almaz.TenantID, message, lively.ID, false}, {almaz.TenantID, message, silent.ID, true},
	}) {
		t.Errorf("whom it is to: %v", to)
	}
	if !slices.Equal(p.texts, []notify.Text{{
		TenantID: almaz.TenantID, Phone: "0911000002", Purpose: notify.DriverMessage,
		Body: "Abyssinia (Almaz) to all drivers: Wait at Modjo.",
	}}) {
		t.Errorf("the texts: %+v", p.texts)
	}
	if len(p.published) != 1 || p.published[0].Type != messaging.BroadcastSent || p.published[0].TenantID != almaz.TenantID ||
		!reflect.DeepEqual(p.published[0].Payload, messaging.Broadcast{
			ID: message, SenderID: almaz.UserID, DriverIDs: []uuid.UUID{lively.ID, silent.ID},
		}) {
		t.Errorf("what the others are told: %+v", p.published)
	}
	if len(p.recorded) != 1 {
		t.Fatalf("%d entries in the log", len(p.recorded))
	}
	if e := p.recorded[0]; e.Action != "drivers_messaged" || e.EntityType != "broadcast" || e.EntityID != message ||
		e.UserID != almaz.UserID || e.TenantID != almaz.TenantID || e.IP != almaz.IP ||
		!reflect.DeepEqual(e.NewValue, map[string]any{"message": "Wait at Modjo.", "drivers": 2, "by_sms": 1}) {
		t.Errorf("the log: %+v", e)
	}
}

// By someone who isn't one of the company's people, as an API key: nobody is named.
func TestSendByNobody(t *testing.T) {
	p, by := onTheRoadNow(lively), almaz
	by.UserID = uuid.Nil
	if _, err := p.broadcasts().Send(t.Context(), by, "Wait."); err != nil {
		t.Fatal(err)
	}
	if sender, ok := p.gave["CreateBroadcast"][0][2].(*uuid.UUID); !ok || sender != nil {
		t.Errorf("the sender: %v", p.gave["CreateBroadcast"][0][2])
	}
}

func TestSendRefused(t *testing.T) {
	for name, c := range map[string]struct {
		drivers []store.ListDriversOnTheRoadRow
		written string
		kind    apperror.Kind
		message string
	}{
		"nobody on the road": {nil, "Wait.", apperror.KindConflict, "No driver has a shipment assigned or on the road right now."},
		"no words":           {[]store.ListDriversOnTheRoadRow{lively}, " ", apperror.KindInvalid, "Write a message."},
		"neither":            {nil, strings.Repeat("a", 501), apperror.KindInvalid, "Keep it under 500 characters: it may go by SMS."},
	} {
		p := onTheRoadNow(c.drivers...)
		sent, err := p.broadcasts().Send(t.Context(), almaz, c.written)
		if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Kind != c.kind || e.Message != c.message {
			t.Errorf("%s: %v", name, err)
		}
		if sent != (domain.Sent{}) || p.committed || len(p.texts)+len(p.published)+len(p.recorded) != 0 {
			t.Errorf("%s: sent all the same: %+v", name, sent)
		}
	}
}

// TestUnsent: when any step fails, the sender is told, and nothing is stored.
func TestUnsent(t *testing.T) {
	all := onTheRoadNow(lively, silent)
	if _, err := all.broadcasts().Send(t.Context(), almaz, "Wait."); err != nil {
		t.Fatal(err)
	}
	if len(all.ran) != 7 {
		t.Errorf("the steps: %v", all.ran)
	}
	for _, step := range all.ran {
		p := onTheRoadNow(lively, silent)
		p.fails[step] = errDown
		if sent, err := p.broadcasts().Send(t.Context(), almaz, "Wait."); !errors.Is(err, errDown) || sent != (domain.Sent{}) || p.committed {
			t.Errorf("when %s fails: %+v, %v", step, sent, err)
		}
	}
}

func TestOnTheRoad(t *testing.T) {
	p := onTheRoadNow(lively, silent)
	drivers, err := p.broadcasts().OnTheRoad(t.Context(), almaz.TenantID)
	if err != nil || !slices.Equal(drivers, []domain.Recipient{
		{ID: lively.ID, Name: "Abebe Kebede", Phone: lively.Phone, LastSyncAt: lively.LastSyncAt, Loads: 2},
		{ID: silent.ID, Name: "Sara Tesfaye", Phone: silent.Phone, Loads: 1},
	}) || !reflect.DeepEqual(p.gave["ListDriversOnTheRoad"], [][]any{{almaz.TenantID}}) {
		t.Errorf("%+v, %v", drivers, err)
	}
	p.fails["ListDriversOnTheRoad"] = errDown
	if _, err := p.broadcasts().OnTheRoad(t.Context(), almaz.TenantID); !errors.Is(err, errDown) {
		t.Errorf("when it can't be read: %v", err)
	}
}

func TestLatest(t *testing.T) {
	p := onTheRoadNow()
	p.finds["ListBroadcasts"] = []any{store.ListBroadcastsRow{
		ID: message, Body: "Wait.", SenderName: "Almaz", CreatedAt: now, Recipients: 5, BySms: 2,
	}}
	sent, err := p.broadcasts().Latest(t.Context(), almaz.TenantID)
	if err != nil || !slices.Equal(sent, []domain.Sent{{ID: message, Body: "Wait.", Sender: "Almaz", At: now, Drivers: 5, Texted: 2}}) ||
		!reflect.DeepEqual(p.gave["ListBroadcasts"], [][]any{{almaz.TenantID, int32(20)}}) {
		t.Errorf("%+v, %v", sent, err)
	}
	p.fails["ListBroadcasts"] = errDown
	if _, err := p.broadcasts().Latest(t.Context(), almaz.TenantID); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestForDriver(t *testing.T) {
	p := onTheRoadNow()
	p.finds["ListDriverBroadcasts"] = []any{store.ListDriverBroadcastsRow{ID: message, Body: "Wait.", SenderName: "Almaz", CreatedAt: now}}
	q := messaging.DriverQuery{
		TenantID: almaz.TenantID, DriverID: lively.ID, IDs: []uuid.UUID{message}, Since: now.Add(-time.Hour), Max: 3,
	}
	got, err := p.broadcasts().ForDriver(t.Context(), p, q)
	if err != nil || !slices.Equal(got, []messaging.Message{{ID: message, Body: "Wait.", Sender: "Almaz", At: now}}) ||
		!reflect.DeepEqual(p.gave["ListDriverBroadcasts"], [][]any{{q.TenantID, q.DriverID, q.IDs, q.Since, q.Max}}) {
		t.Errorf("%+v, %v; asked %v", got, err, p.gave["ListDriverBroadcasts"])
	}
	p.fails["ListDriverBroadcasts"] = errDown
	if _, err := p.broadcasts().ForDriver(t.Context(), p, q); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestDeleteOld(t *testing.T) {
	p := onTheRoadNow()
	if err := p.broadcasts().DeleteOld(t.Context()); err != nil ||
		!reflect.DeepEqual(p.gave["DeleteOldBroadcasts"], [][]any{{now.AddDate(0, 0, -180)}}) {
		t.Errorf("deleted before %v, %v", p.gave["DeleteOldBroadcasts"], err)
	}
	p.fails["DeleteOldBroadcasts"] = errDown
	if err := p.broadcasts().DeleteOld(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("when they can't be: %v", err)
	}
}
