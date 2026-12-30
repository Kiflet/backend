package http

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/app"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/jobs"
)

var kebede = identity.Actor{Name: "Kebede", Role: "platform_admin"}

// watched plays the system.
type watched struct {
	now   app.Health
	fails error
	by    identity.Actor
}

func (w *watched) Health(_ context.Context, by identity.Actor) (app.Health, error) {
	w.by = by
	return w.now, w.fails
}

// look is the answer of a server that keeps its files where it is said.
func (w *watched) look(files Files) *httptest.ResponseRecorder {
	h := New(Deps{System: w, Server: Server{
		Version: "abc123", StartedAt: now, Schema: 20261230, Dashboards: func() int { return 6 }, Files: files,
		Services: []Service{
			{Code: domain.SMS, Provider: "ethio", State: domain.Live},
			{Code: domain.Email, Provider: "mock", State: domain.Simulated},
		},
	}})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r, out := httptest.NewRequest(http.MethodGet, "/health", http.NoBody), httptest.NewRecorder()
	ops.GetPlatformHealth(out, r.WithContext(identity.WithActor(r.Context(), kebede)))
	return out
}

func TestGetPlatformHealth(t *testing.T) {
	w := &watched{now: app.Health{
		Database: app.Database{Reply: 1239 * time.Microsecond, Size: 4096, Schema: 20261201, Open: 5, Used: 2},
		Events:   3, OldestEvent: 90 * time.Second, Questions: 4, LastBackupAt: new(now.Add(-time.Hour)),
		Jobs: []jobs.Status{
			{Job: jobs.Job{Name: "eta_check", Label: "Late loads", Every: time.Minute}, State: jobs.NotRunning},
			{
				Job:   jobs.Job{Name: "retention", Label: "Data retention", Every: time.Hour},
				State: jobs.Failing, Last: &jobs.Went{
					StartedAt: now, Took: 1500 * time.Millisecond, Error: new("no"), LastOK: new(now), Runs: 9, Failures: 2,
				},
			},
		},
		Messages: []app.Messages{{Channel: "sms", Status: "queued", Count: 2, Oldest: now}},
	}}
	got := read[api.PlatformHealth](t, w.look(Files{Bucket: "kiflet"}))
	if w.by != kebede {
		t.Errorf("asked by %+v", w.by)
	}
	utc := now.UTC()
	want := api.PlatformHealth{
		Version: "abc123", StartedAt: utc, LiveConnections: 6, TicketsWaiting: 4, LastBackupAt: new(utc.Add(-time.Hour)),
		Database: api.HealthDatabase{
			ReplyMs: 1.24, SizeBytes: 4096, ConnectionsOpen: 5, ConnectionsUsed: 2,
			SchemaVersion: 20261201, SchemaNeeded: 20261230,
		},
		Events: api.HealthEvents{Waiting: 3, OldestSeconds: 90},
		Jobs: []api.HealthJob{
			{
				Job:   api.CodeLabel{Code: "eta_check", Label: "Late loads"},
				State: api.CodeLabel{Code: "not_running", Label: "Not running"}, EverySeconds: 60,
			},
			{
				Job:   api.CodeLabel{Code: "retention", Label: "Data retention"},
				State: api.CodeLabel{Code: "failing", Label: "Failing"}, EverySeconds: 3600,
				LastRunAt: &utc, TookMs: new(1500), Error: new("no"), LastOkAt: &utc, Runs: 9, Failures: 2,
			},
		},
		Messages: []api.HealthMessages{{
			Channel: got.Messages[0].Channel, Status: got.Messages[0].Status, Count: 2, OldestAt: utc,
		}},
		Services: []api.HealthService{
			{Service: got.Services[0].Service, Provider: "ethio", State: api.CodeLabel{Code: "live", Label: "Live"}},
			{Service: got.Services[1].Service, Provider: "mock", State: api.CodeLabel{Code: "simulated", Label: "Simulated"}},
		},
		Storage: api.HealthStorage{Place: "s3", Bucket: new("kiflet")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want\n%+v", got, want)
	}
	for _, named := range []api.CodeLabel{got.Messages[0].Channel, got.Messages[0].Status, got.Services[0].Service} {
		if named.Label == "" || named.Label == named.Code {
			t.Errorf("%q has no words", named.Code)
		}
	}
	w.fails = identity.ErrNotAllowed
	if out := w.look(Files{}); out.Code != http.StatusForbidden {
		t.Errorf("refused: %d %s", out.Code, out.Body)
	}
}

func TestStorage(t *testing.T) {
	disk := func(free, total uint64, err error) Files {
		return Files{OnDisk: true, Bucket: "unused", Room: func() (uint64, uint64, error) { return free, total, err }}
	}
	const gibibyte = 1 << 30
	for name, tt := range map[string]struct {
		files Files
		want  api.HealthStorage
	}{
		"a bucket":          {Files{Bucket: "kiflet"}, api.HealthStorage{Place: "s3", Bucket: new("kiflet")}},
		"a nameless bucket": {Files{}, api.HealthStorage{Place: "s3"}},
		"a disk": {
			disk(50*gibibyte, 100*gibibyte, nil),
			api.HealthStorage{Place: "local", FreeBytes: new(50 * gibibyte), TotalBytes: new(100 * gibibyte)},
		},
		"a disk nearly full": {
			disk(gibibyte, 100*gibibyte, nil),
			api.HealthStorage{Place: "local", FreeBytes: new(gibibyte), TotalBytes: new(100 * gibibyte), Low: true},
		},
		"a disk that can't be measured": {disk(0, 0, errDown), api.HealthStorage{Place: "local"}},
	} {
		if got := tt.files.json(); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}
