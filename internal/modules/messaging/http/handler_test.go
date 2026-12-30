package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	almaz   = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz"}
	errDown = errors.New("the connection was lost")
)

// played plays the use cases: it answers with what it is given.
type played struct {
	drivers []domain.Recipient
	sent    []domain.Sent
	written string
	fails   map[string]error
}

func (p *played) OnTheRoad(_ context.Context, tenantID uuid.UUID) ([]domain.Recipient, error) {
	if tenantID != almaz.TenantID {
		return nil, errors.New("another company's")
	}
	return p.drivers, p.fails["OnTheRoad"]
}

func (p *played) Latest(_ context.Context, tenantID uuid.UUID) ([]domain.Sent, error) {
	if tenantID != almaz.TenantID {
		return nil, errors.New("another company's")
	}
	return p.sent, p.fails["Latest"]
}

func (p *played) Send(_ context.Context, by identity.Actor, written string) (domain.Sent, error) {
	if by != almaz {
		return domain.Sent{}, errors.New("by someone else")
	}
	p.written = written
	return domain.Sent{Drivers: 3, Texted: 1}, p.fails["Send"]
}

// ask is the answer to a request of the company's office.
func (p *played) ask(method, body string) *httptest.ResponseRecorder {
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(p, func() time.Time { return now })}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Get("/broadcasts", ops.ListBroadcasts)
	r.Post("/broadcasts", ops.SendBroadcast)
	q := httptest.NewRequest(method, "/broadcasts", strings.NewReader(body))
	q.Header.Set("Content-Type", "application/json")
	ctx := identity.WithPrincipal(q.Context(), &identity.Principal{TenantID: almaz.TenantID})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q.WithContext(identity.WithActor(ctx, almaz)))
	return w
}

func TestListBroadcasts(t *testing.T) {
	abebe, message := uuid.New(), uuid.New()
	p := &played{
		drivers: []domain.Recipient{
			{ID: abebe, Name: "Abebe Kebede", Phone: new("0911000001"), LastSyncAt: new(now.Add(-time.Hour)), Loads: 2},
			{Name: "Sara Tesfaye"},
		},
		sent: []domain.Sent{{ID: message, Body: "Wait.", Sender: "Almaz", At: now, Drivers: 5, Texted: 2}},
	}
	w := p.ask(http.MethodGet, "")
	var got api.Broadcasts
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("status %d, %v: %s", w.Code, err, w.Body)
	}
	if want := []api.BroadcastRecipient{
		{
			Id: abebe, Name: "Abebe Kebede", Loads: 2, BySms: true, LastSyncAt: new(now.Add(-time.Hour).UTC()),
			Connection: api.CodeLabel{Code: "stale", Label: "Not heard from recently"},
		},
		{Name: "Sara Tesfaye", Connection: api.CodeLabel{Code: "never", Label: "Never connected"}},
	}; !reflect.DeepEqual(got.Recipients, want) {
		t.Errorf("the drivers: %+v", got.Recipients)
	}
	if !slices.Equal(got.Sent, []api.Broadcast{{Id: message, Body: "Wait.", Sender: "Almaz", At: now.UTC(), Drivers: 5, BySms: 2}}) {
		t.Errorf("sent: %+v", got.Sent)
	}
	if !slices.Equal(got.QuickMessages, shipments.QuickMessages) || len(got.QuickMessages) == 0 {
		t.Errorf("to choose from: %q", got.QuickMessages)
	}
	if none := (&played{}).ask(http.MethodGet, "").Body.String(); !strings.Contains(none, `"recipients":[]`) || !strings.Contains(none, `"sent":[]`) {
		t.Errorf("with none: %s", none)
	}
	for _, what := range []string{"OnTheRoad", "Latest"} {
		if w := (&played{fails: map[string]error{what: errDown}}).ask(http.MethodGet, ""); w.Code != http.StatusInternalServerError {
			t.Errorf("when %s fails: status %d", what, w.Code)
		}
	}
}

func TestSendBroadcast(t *testing.T) {
	p := &played{}
	w := p.ask(http.MethodPost, `{"body": "Wait at Modjo."}`)
	if w.Code != http.StatusCreated || strings.TrimSpace(w.Body.String()) != `{"by_sms":1,"drivers":3}` || p.written != "Wait at Modjo." {
		t.Errorf("status %d: %s, sent %q", w.Code, w.Body, p.written)
	}
	p.fails = map[string]error{"Send": apperror.Conflict("Nobody is on the road.")}
	if w := p.ask(http.MethodPost, `{"body": "Wait."}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Nobody is on the road.") {
		t.Errorf("refused: status %d: %s", w.Code, w.Body)
	}
}
