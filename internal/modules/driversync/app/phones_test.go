package app

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestKeepReport(t *testing.T) {
	p, id := onDuty(), uuid.New()
	p.finds["AddDiagnostics"] = []any{id}
	from := domain.App{Platform: "android", Version: "1.2.0"}
	got, err := NewPhones(p, p.clock).KeepReport(t.Context(), abebe, from, domain.Report{
		DeviceID: "tecno", Device: &domain.Health{Model: "Spark"}, Log: []domain.LogLine{{At: "09:00", Kind: "sync_failed"}},
	})
	if err != nil || got != id {
		t.Fatalf("%v, %v", got, err)
	}
	if kept := p.gave["AddDiagnostics"]; !reflect.DeepEqual(kept, [][]any{{
		company, abebe.UserID, "tecno", "android", new("1.2.0"), (*string)(nil),
		[]byte(`{"device_id":"tecno","device":{"model":"Spark","os_version":"","location":"","precise":null,` +
			`"notifications":null,"battery_exempt":null,"recording":null,"last_fix_at":null,"positions_waiting":null,` +
			`"oldest_waiting_at":null,"data_today_kb":null},"log":[{"at":"09:00","kind":"sync_failed"}]}`),
	}}) {
		t.Errorf("kept %s", kept)
	}

	if _, err := NewPhones(p, p.clock).KeepReport(t.Context(), abebe, from, domain.Report{}); err != nil {
		t.Fatal(err)
	}
	if kept := p.gave["AddDiagnostics"][1][6]; string(kept.([]byte)) != `{"device_id":"","log":[]}` {
		t.Errorf("an empty report is kept as %s", kept)
	}
	_, err = NewPhones(p, p.clock).KeepReport(t.Context(), abebe, from, domain.Report{Log: make([]domain.LogLine, 2001)})
	if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Field != "log" || len(p.gave["AddDiagnostics"]) != 2 {
		t.Errorf("one too long: %v", err)
	}
}

func TestList(t *testing.T) {
	p, at := onDuty(), now.Add(-time.Hour)
	p.finds["ListDevices"] = []any{
		store.DriverDevice{
			TenantID: company, DriverID: abebe.UserID, DeviceID: "tecno", Platform: "android", AppVersion: new("1.2.0"),
			Model: new("Spark"), BatteryLevel: new(int32(62)), ClockOffsetSeconds: new(int32(-90)), Recording: new(false),
			RecordingStoppedAt: &at, FirstSyncAt: at, LastSyncAt: now,
		},
		store.DriverDevice{Platform: "pwa"},
	}
	got, err := NewPhones(p, p.clock).List(t.Context(), company, abebe.UserID)
	if want := []domain.Device{
		{
			TenantID: company, DriverID: abebe.UserID, ID: "tecno", App: domain.App{Platform: "android", Version: "1.2.0"},
			Health: domain.Health{Model: "Spark", Recording: new(false)}, Battery: new(62), ClockOffset: new(-90 * time.Second),
			RecordingStoppedAt: at, FirstSyncAt: at, LastSyncAt: now,
		},
		{App: domain.App{Platform: "pwa"}},
	}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v; want %+v", got, err, want)
	}
}

func TestLastSync(t *testing.T) {
	p := onDuty()
	phones := NewPhones(p, p.clock)
	if at, err := phones.LastSync(t.Context(), p, abebe.UserID); err != nil || !at.IsZero() {
		t.Errorf("one never heard from: %v, %v", at, err)
	}
	p.finds["GetLastSync"] = []any{&now}
	if at, err := phones.LastSync(t.Context(), p, abebe.UserID); err != nil || !at.Equal(now) {
		t.Errorf("%v, %v", at, err)
	}
}

func TestReports(t *testing.T) {
	p, report := onDuty(), uuid.New()
	phones := NewPhones(p, p.clock)
	if _, err := phones.Diagnostics(t.Context(), company, abebe.UserID, report); !errors.Is(err, ErrNoReport) {
		t.Errorf("a report that isn't there: %v", err)
	}
	p.finds["GetDiagnostics"] = []any{[]byte(`{"log":[]}`)}
	if raw, err := phones.Diagnostics(t.Context(), company, abebe.UserID, report); err != nil || string(raw) != `{"log":[]}` ||
		!reflect.DeepEqual(p.gave["GetDiagnostics"][1], []any{report, abebe.UserID, company}) {
		t.Errorf("%s, %v, asked %v", raw, err, p.gave["GetDiagnostics"])
	}
	p.finds["ListDiagnostics"] = []any{store.ListDiagnosticsRow{
		ID: report, DeviceID: "tecno", Platform: "android", AppBuild: new("7"), CreatedAt: now,
	}}
	list, err := phones.ListDiagnostics(t.Context(), company, abebe.UserID)
	if err != nil || !reflect.DeepEqual(list, []domain.Diagnostics{
		{ID: report, DeviceID: "tecno", App: domain.App{Platform: "android", Build: "7"}, CreatedAt: now},
	}) {
		t.Errorf("%+v, %v", list, err)
	}
}

func TestDeleteOldPhones(t *testing.T) {
	p := onDuty()
	phones := NewPhones(p, p.clock)
	if err := phones.DeleteOld(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["PruneDevices"]; !reflect.DeepEqual(got, [][]any{{now.Add(-90 * 24 * time.Hour), now.Add(-30 * 24 * time.Hour)}}) {
		t.Errorf("before %v", got)
	}
	if err := phones.Forget(t.Context(), p, company, abebe.UserID); err != nil ||
		!reflect.DeepEqual(p.gave["ForgetDevices"], [][]any{{abebe.UserID, company}}) {
		t.Errorf("forgot %v, %v", p.gave["ForgetDevices"], err)
	}
}

func TestPhonesWithoutPostgres(t *testing.T) {
	p := onDuty()
	phones := NewPhones(p, p.clock)
	for query, ask := range map[string]func() error{
		"ListDevices":     func() error { _, err := phones.List(t.Context(), company, abebe.UserID); return err },
		"GetLastSync":     func() error { _, err := phones.LastSync(t.Context(), p, abebe.UserID); return err },
		"ListDiagnostics": func() error { _, err := phones.ListDiagnostics(t.Context(), company, abebe.UserID); return err },
		"GetDiagnostics":  func() error { _, err := phones.Diagnostics(t.Context(), company, abebe.UserID, uuid.New()); return err },
		"AddDiagnostics": func() error {
			_, err := phones.KeepReport(t.Context(), abebe, domain.App{}, domain.Report{})
			return err
		},
		"PruneDevices":  func() error { return phones.DeleteOld(t.Context()) },
		"ForgetDevices": func() error { return phones.Forget(t.Context(), p, company, abebe.UserID) },
	} {
		p.fails[query] = errDown
		if err := ask(); !errors.Is(err, errDown) {
			t.Errorf("when %s fails: %v", query, err)
		}
	}
}
