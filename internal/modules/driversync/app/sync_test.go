package app

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var load, other = uuid.UUID{11}, uuid.UUID{12}

func ago(d time.Duration) time.Time { return now.Add(-d) }

func moved(to string, at time.Time) SentStatus {
	return SentStatus{Load: load, StatusChange: shipments.StatusChange{Status: to, ClientID: to, At: at}}
}

// What the driver did is done in the order in which it happened, by our clock, and their
// messages after it.
func TestSyncInOrder(t *testing.T) {
	p, slow := onDuty(), ago(time.Hour) // the phone is an hour slow
	a, err := p.sync().Sync(t.Context(), abebe, Sent{
		PhoneTime:  &slow,
		Statuses:   []SentStatus{moved("arrived", ago(80*time.Minute)), moved("in_transit", ago(3*time.Hour))},
		Deliveries: []proof.Recorded{{Load: load, ClientID: "proof", ReceivedBy: "Sara", At: ago(70 * time.Minute)}},
		Messages:   []SentMessage{{Load: load, ClientID: "note", Text: "On my way", At: ago(4 * time.Hour)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"in_transit", "arrived", "delivered to Sara", "On my way"}; !slices.Equal(p.did, want) {
		t.Errorf("done: %v, want %v", p.did, want)
	}
	if !p.moved[0].At.Equal(ago(2*time.Hour)) || !p.moved[1].At.Equal(ago(20*time.Minute)) || !p.proved[0].At.Equal(ago(10*time.Minute)) {
		t.Errorf("the times: %v, %v, %v", p.moved[0].At, p.moved[1].At, p.proved[0].At)
	}
	if got := p.gave["WriteToOffice"]; !reflect.DeepEqual(got, [][]any{{abebe, load, "On my way", "note", ago(3 * time.Hour)}}) {
		t.Errorf("the message: %v", got)
	}
	if want := []domain.Result{
		{Kind: "status", ClientID: "in_transit"}, {Kind: "status", ClientID: "arrived"}, {Kind: "pod", ClientID: "proof"},
		{Kind: "message", ClientID: "note"},
	}; !slices.Equal(a.Results, want) || !a.At.Equal(now) {
		t.Errorf("the results: %+v at %v", a.Results, a.At)
	}
}

// Each item is answered for itself: one that can't be kept doesn't hold up the others.
func TestSyncRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want *domain.Refusal
	}{
		"a status that the load has already": {shipments.ErrSameStatus, nil},
		"a load that isn't theirs":           {apperror.Forbidden("Not yours."), &domain.Refusal{Code: "not_found", Message: "Not yours."}},
		"a character that can't be kept":     {&pgconn.PgError{Code: "22021"}, &domain.Unkeepable},
		"a fault of ours":                    {errDown, &domain.Fault},
	} {
		p := onDuty()
		p.fails["Change"] = c.err
		a, err := p.sync().Sync(t.Context(), abebe, Sent{
			Statuses: []SentStatus{moved("in_transit", now)}, Messages: []SentMessage{{Load: load, Text: "Hello"}},
		})
		if err != nil || len(a.Results) != 2 || !reflect.DeepEqual(a.Results[0].Refused, c.want) || a.Results[1].Refused != nil {
			t.Errorf("%s: %+v, %v", name, a.Results, err)
		}
		if logged := p.log.Len() > 0; logged != (c.err == errDown) { //nolint:errorlint // the very error
			t.Errorf("%s: logged %q", name, p.log.String())
		}
	}

	// What names no load is for one that isn't there; nothing is asked of the others.
	p := onDuty()
	a, err := p.sync().Sync(t.Context(), abebe, Sent{
		Statuses: make([]SentStatus, 1), Deliveries: make([]proof.Recorded, 1), Messages: make([]SentMessage, 1),
	})
	if err != nil || len(a.Results) != 3 || len(p.did) != 0 {
		t.Fatalf("%+v, %v, did %v", a.Results, err, p.did)
	}
	for _, r := range a.Results {
		if r.Refused == nil || r.Refused.Code != domain.RefusedNotFound || r.Refused.Message != "Shipment not found." {
			t.Errorf("a %s for no load: %+v", r.Kind, r.Refused)
		}
	}
}

// A phone that was offline for weeks sends more than one sync takes.
func TestSyncTakesSoMuch(t *testing.T) {
	p := onDuty()
	a, err := p.sync().Sync(t.Context(), abebe, Sent{
		Statuses: make([]SentStatus, 201), Deliveries: make([]proof.Recorded, 21), Messages: make([]SentMessage, 101),
		Fixes: make([]tracking.Fix, 5001),
	})
	if err != nil || len(a.Results) != 200+20+100 || a.Stored != 5000 {
		t.Errorf("%d results, %d positions, %v", len(a.Results), a.Stored, err)
	}
}

func TestSyncPositions(t *testing.T) {
	p, fast := onDuty(), ago(-time.Minute)
	p.carried = []uuid.UUID{load}
	fixes := []tracking.Fix{
		{ClientID: "a", ShipmentID: load, RecordedAt: now}, {ClientID: "b", RecordedAt: ago(time.Hour)}, {ClientID: "c", ShipmentID: load},
	}
	sent := Sent{PhoneTime: &fast, Fixes: fixes}
	sent.Phone.ID = "tecno"
	a, err := p.sync().Sync(t.Context(), abebe, sent)
	if err != nil || a.Stored != 3 {
		t.Fatalf("%d taken, %v", a.Stored, err)
	}
	if want := (tracking.Sent{DeviceID: "tecno", Carried: map[uuid.UUID]bool{load: true}, Fixes: []tracking.Fix{
		{ClientID: "a", ShipmentID: load, RecordedAt: ago(time.Minute)}, {ClientID: "b", RecordedAt: ago(61 * time.Minute)},
		{ClientID: "c", ShipmentID: load, RecordedAt: now},
	}}); !reflect.DeepEqual(p.trail, want) {
		t.Errorf("%+v, want %+v", p.trail, want)
	}
	if got := p.gave["HeldAmong"]; !reflect.DeepEqual(got, [][]any{{shipments.HeldQuery{
		TenantID: company, DriverID: abebe.UserID, Ids: []uuid.UUID{load},
	}}}) {
		t.Errorf("whose loads they are: %v", got)
	}
	if !fixes[0].RecordedAt.Equal(now) {
		t.Error("what was sent was changed")
	}
}

func TestSyncPhone(t *testing.T) {
	p, slow, fix := onDuty(), ago(time.Minute), ago(time.Hour)
	sent := Sent{
		PhoneTime: &slow, Settings: &fleet.AppSettings{Language: new("fr"), Vibrate: new(true)},
		Phone: domain.Device{
			ID: "tecno", App: domain.App{Platform: "android", Version: "1.2.0"}, Battery: new(62),
			Health: domain.Health{LastFixAt: &fix},
		},
	}
	if _, err := p.sync().Sync(t.Context(), abebe, sent); err != nil {
		t.Fatal(err)
	}
	said := p.gave["ReportDevice"]
	if len(said) != 1 {
		t.Fatalf("the phone reported %d times", len(said))
	}
	for _, want := range []any{abebe.UserID, company, "tecno", "android", new(int32(62)), new(int32(60)), new(ago(59 * time.Minute))} {
		if !slices.ContainsFunc(said[0], func(got any) bool { return reflect.DeepEqual(got, want) }) {
			t.Errorf("%v isn't in what the phone said: %v", want, said[0])
		}
	}
	// A language that there are no words in is left as it was.
	if want := []fleet.AppSettings{{Vibrate: new(true)}}; !reflect.DeepEqual(p.chosen, want) {
		t.Errorf("the settings: %+v", p.chosen)
	}
	if !reflect.DeepEqual(p.gave["DriverBack"], [][]any{{abebe.UserID}}) {
		t.Errorf("the alert: %v", p.gave["DriverBack"])
	}
	for _, lang := range []string{"am", "en"} {
		sent.Settings = &fleet.AppSettings{Language: &lang}
		if _, err := p.sync().Sync(t.Context(), abebe, sent); err != nil || *p.chosen[len(p.chosen)-1].Language != lang {
			t.Errorf("%s wasn't kept: %v", lang, err)
		}
	}

	// Neither of these is worth having the phone send everything again.
	for _, step := range []string{"ReportDevice", "DriverBack"} {
		p := onDuty()
		p.fails[step] = errDown
		if _, err := p.sync().Sync(t.Context(), abebe, sent); err != nil || !strings.Contains(p.log.String(), errDown.Error()) {
			t.Errorf("when %s fails: %v, logged %q", step, err, p.log.String())
		}
	}
}

// full is what a phone gets that has no cursor to carry on from.
func full(t *testing.T, p *played, since string) Answer {
	t.Helper()
	a, err := p.sync().Sync(t.Context(), abebe, Sent{Since: since})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSyncEverything(t *testing.T) {
	p := onDuty()
	p.feedOf(40)
	p.loads = []shipments.Shipment{
		{ID: load, DriverID: &abebe.UserID, VehicleID: &truck, CustomerPhone: "0922000001"},
		{ID: other, DriverID: &abebe.UserID, CustomerPhone: "0922000002"},
	}
	p.notes = []shipments.DriverMessage{{ID: uuid.UUID{21}, ShipmentID: load, EventType: "note", Note: new("Call me."), CreatedAt: now}}
	p.toAll = []messaging.Message{{ID: uuid.UUID{22}, Body: "Wait at Modjo.", Sender: "Almaz", At: now}}
	a := full(t, p, "")
	if !a.Full || a.More || a.TakenSince != nil || a.Removed != nil {
		t.Errorf("a full download: %+v", a)
	}
	if want := []domain.Load{
		{Shipment: p.loads[0], Plate: "3-A12345", SignedBefore: []string{"Sara", "Hana"}}, {Shipment: p.loads[1]},
	}; !reflect.DeepEqual(a.Loads, want) {
		t.Errorf("the loads: %+v", a.Loads)
	}
	if want := []domain.Message{
		{ID: uuid.UUID{21}, Load: load, Text: "Call me.", At: now}, {ID: uuid.UUID{22}, Text: "Wait at Modjo.", From: "Almaz", At: now},
	}; !slices.Equal(a.Messages, want) {
		t.Errorf("the messages: %+v", a.Messages)
	}
	profile := domain.Profile{
		ID: abebe.UserID.String(), Name: "Abebe Kebede", Phone: "0911000001", Company: "Abyssinia", Vehicle: "3-A12345",
		SMSNumber: "8181", OfficePhone: "0115000000", Settings: domain.Settings{Language: "am", Vibrate: true},
	}
	digest, err := profile.Digest()
	if err != nil || a.Profile == nil || *a.Profile != profile {
		t.Errorf("the profile: %+v, %v", a.Profile, err)
	}
	if want := (domain.Cursor{Driver: abebe.UserID, Seq: 40, Profile: digest}).String(); a.Cursor != want {
		t.Errorf("the cursor: %s, want %s", a.Cursor, want)
	}
	week := now.AddDate(0, 0, -7)
	if got := p.gave["DriverMessages"][0][0]; !reflect.DeepEqual(got, shipments.DriverMessagesQuery{
		TenantID: company, DriverID: &abebe.UserID, Since: week, MaxMessages: 50,
	}) {
		t.Errorf("asked for the messages: %+v", got)
	}
	if got := p.gave["ForDriver"][0][0]; !reflect.DeepEqual(got, messaging.DriverQuery{
		TenantID: company, DriverID: abebe.UserID, Since: week, Max: 50,
	}) {
		t.Errorf("asked for those to every driver: %+v", got)
	}

	// A cursor of another driver, one past the feed's end, and one from before what was
	// deleted get a full download too; so does the time that an old PWA sends, with the
	// loads taken from the driver since.
	p.finds["GetFeedHead"] = []any{store.GetFeedHeadRow{Seq: 40, PrunedThrough: 10}}
	for name, c := range map[string]domain.Cursor{
		"another driver's": {Driver: uuid.UUID{3}, Seq: 40}, "past the end": {Driver: abebe.UserID, Seq: 41},
		"from before what is left": {Driver: abebe.UserID, Seq: 9},
	} {
		if a := full(t, p, c.String()); !a.Full || a.Profile == nil {
			t.Errorf("with a cursor %s: %+v", name, a)
		}
	}
	a = full(t, p, "2026-12-29T09:00:00Z")
	if !a.Full || !slices.Equal(a.TakenSince, []uuid.UUID{{77}}) || !reflect.DeepEqual(p.gave["UnassignedFromDriverSince"], [][]any{{
		shipments.UnassignedQuery{TenantID: company, DriverID: &abebe.UserID, Since: ago(24 * time.Hour)},
	}}) {
		t.Errorf("an old PWA: %+v, asked %v", a.TakenSince, p.gave["UnassignedFromDriverSince"])
	}
}

func TestSyncChanges(t *testing.T) {
	p := onDuty()
	gone, reassigned, cancelled := uuid.UUID{13}, uuid.UUID{14}, uuid.UUID{15}
	row := func(seq int64, kind string, ref uuid.UUID, op, why string) store.ListFeedEntriesRow {
		return store.ListFeedEntriesRow{Seq: seq, Kind: kind, RefID: ref, Op: op, Reason: why}
	}
	p.feedOf(46,
		row(41, "shipment", load, "upsert", ""), row(42, "shipment", gone, "upsert", ""),
		row(43, "shipment", reassigned, "remove", "reassigned"), row(44, "shipment", cancelled, "upsert", ""),
		row(45, "message", uuid.UUID{21}, "upsert", ""), row(46, "broadcast", uuid.UUID{22}, "upsert", ""),
	)
	p.loads = []shipments.Shipment{
		{ID: load, DriverID: &abebe.UserID, Status: "in_transit"}, {ID: reassigned, DriverID: &uuid.UUID{3}, Status: "assigned"},
		{ID: cancelled, Status: "cancelled"}, // since this page of the feed was read
	}
	p.notes = []shipments.DriverMessage{{ID: uuid.UUID{21}}}
	p.toAll = []messaging.Message{{ID: uuid.UUID{22}}}
	held := full(t, onDuty(), "") // for the profile's digest
	c, ok := domain.ParseCursor(held.Cursor)
	if !ok {
		t.Fatal("no cursor")
	}
	c.Seq = 40
	a := full(t, p, c.String())
	if a.Full || a.More || a.Profile != nil {
		t.Errorf("what is new: %+v", a)
	}
	if len(a.Loads) != 1 || a.Loads[0].ID != load || len(a.Messages) != 2 || !slices.Equal(a.Removed, []domain.Removed{
		{Load: gone, Reason: "unassigned"}, {Load: reassigned, Reason: "reassigned"}, {Load: cancelled, Reason: "cancelled"},
	}) {
		t.Errorf("the loads %+v, removed %+v, messages %+v", a.Loads, a.Removed, a.Messages)
	}
	if c.Seq = 46; a.Cursor != c.String() {
		t.Errorf("the cursor: %s, want %s", a.Cursor, c)
	}
	if got := p.gave["ListFeedEntries"]; !reflect.DeepEqual(got, [][]any{{abebe.UserID, company, int64(40), int32(500)}}) {
		t.Errorf("asked of the feed: %v", got)
	}

	// Nothing new: nothing else is asked for, and the cursor stays.
	p = onDuty()
	p.feedOf(46)
	if a := full(t, p, c.String()); a.Cursor != c.String() || len(p.gave["ByIDs"])+len(p.gave["DriverMessages"])+len(p.gave["ForDriver"]) != 0 {
		t.Errorf("with nothing new: %+v, ran %v", a, p.ran)
	}
	// A changed profile goes with it, and a full page says that there is more.
	p.person.VehicleID = nil
	for i := range int64(500) {
		p.feedOf(1000, row(47+i, "message", uuid.New(), "upsert", ""))
	}
	if a := full(t, p, c.String()); !a.More || a.Profile == nil || a.Profile.Vehicle != "" || a.Full {
		t.Errorf("with a changed profile and a full page: more %v, %+v", a.More, a.Profile)
	}
}

// A usual vehicle that isn't there any more is none.
func TestProfileWithoutItsVehicle(t *testing.T) {
	p := onDuty()
	p.fails["Vehicle"] = fleet.ErrNoVehicle
	if a := full(t, p, ""); a.Profile == nil || a.Profile.Vehicle != "" {
		t.Errorf("%+v", a.Profile)
	}
}

// When anything that it reads can't be read, the phone gets no half an answer, and
// sends the same again.
func TestSyncFails(t *testing.T) {
	changed := func() (*played, Sent) {
		p := onDuty()
		p.feedOf(3,
			store.ListFeedEntriesRow{Seq: 1, Kind: "shipment", RefID: load}, store.ListFeedEntriesRow{Seq: 2, Kind: "message"},
			store.ListFeedEntriesRow{Seq: 3, Kind: "broadcast"},
		)
		p.loads = []shipments.Shipment{{ID: load, DriverID: &abebe.UserID}}
		return p, Sent{Since: domain.Cursor{Driver: abebe.UserID}.String()}
	}
	everything := func() (*played, Sent) {
		p, sent := changed()
		sent.Since, sent.Fixes, sent.Settings = "2026-12-29T09:00:00Z", make([]tracking.Fix, 1), &fleet.AppSettings{}
		return p, sent
	}
	tried := map[string]bool{}
	for _, start := range []func() (*played, Sent){changed, everything} {
		all, sent := start()
		if _, err := all.sync().Sync(t.Context(), abebe, sent); err != nil {
			t.Fatal(err)
		}
		for _, step := range append(all.ran, "Commit") {
			if step == "ReportDevice" || step == "DriverBack" || step == "Take" {
				continue // TestSyncPhone; Take says how many it took
			}
			tried[step] = true
			p, sent := start()
			p.fails[step] = errDown
			if a, err := p.sync().Sync(t.Context(), abebe, sent); !errors.Is(err, errDown) || !reflect.DeepEqual(a, Answer{}) {
				t.Errorf("when %s fails: %v", step, err)
			}
		}
	}
	if len(tried) != 15 {
		t.Errorf("%d steps can fail: %v", len(tried), tried)
	}
}
