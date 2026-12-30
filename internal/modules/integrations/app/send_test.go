package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/work"
)

// receiver plays the companies' own systems.
type receiver struct {
	answers answer
	fails   error
	// slow is how long it takes, and then what it does before it answers.
	slow  time.Duration
	then  func()
	mu    sync.Mutex
	got   []message
	urls  []string
	now   int
	busy  int // the most at a time
	broke bool
}

func (r *receiver) post(ctx context.Context, url string, m message) (answer, error) {
	r.mu.Lock()
	r.got, r.urls = append(r.got, m), append(r.urls, url)
	r.now++
	r.busy = max(r.busy, r.now)
	r.mu.Unlock()
	time.Sleep(r.slow)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.then != nil {
		r.then()
	}
	r.now--
	r.broke = r.broke || ctx.Err() != nil
	return r.answers, r.fails
}

// sending are the webhooks with this receiver at the other end.
func (p *played) sending(r *receiver) *Webhooks {
	w := p.webhooks()
	w.poster = r
	p.finds["GetTarget"] = []any{store.GetTargetRow{Url: erpURL, Secret: erp.Secret, Active: true}}
	return w
}

func claimed(attempts int32) store.WebhookDelivery {
	return store.WebhookDelivery{
		ID: uuid.New(), TenantID: company, EndpointID: erp.ID, EventID: uuid.New(), EventType: domain.Delivered,
		Payload: []byte(`{"type":"shipment.delivered"}`), Status: "sending", Attempts: attempts,
	}
}

func TestSend(t *testing.T) {
	took := new(int32(1500))
	for name, c := range map[string]struct {
		attempts int32
		answers  answer
		fails    error
		query    string
		given    func(m store.WebhookDelivery) []any
	}{
		"taken": {
			1, answer{204, "", 1500 * time.Millisecond}, nil, "MarkMessageDelivered",
			func(m store.WebhookDelivery) []any {
				return []any{new(int32(204)), (*string)(nil), took, m.ID, company}
			},
		},
		"refused": {
			1, answer{503, "busy", 1500 * time.Millisecond}, nil, "RetryMessage",
			func(m store.WebhookDelivery) []any {
				return []any{
					new(int32(503)), new("busy"), took, new("The receiver answered 503 Service Unavailable."),
					now.Add(time.Minute), m.ID, company,
				}
			},
		},
		"sent elsewhere": {
			6, answer{302, "", 1500 * time.Millisecond}, nil, "RetryMessage",
			func(m store.WebhookDelivery) []any {
				return []any{
					new(int32(302)), (*string)(nil), took, new("The receiver answered 302 Found."),
					now.Add(12 * time.Hour), m.ID, company,
				}
			},
		},
		"not reached, for the last time": {
			7, answer{Took: 1500 * time.Millisecond}, syscall.ECONNREFUSED, "MarkMessageFailed",
			func(m store.WebhookDelivery) []any {
				return []any{
					(*int32)(nil), (*string)(nil), took, new("The receiver refused the connection."), m.ID, company,
				}
			},
		},
	} {
		p, m := newPlayed(), claimed(c.attempts)
		p.finds["ClaimMessagesByID"] = []any{m}
		r := &receiver{answers: c.answers, fails: c.fails}
		if err := p.sending(r).Deliver(t.Context(), []uuid.UUID{m.ID}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, want := p.gave[c.query], [][]any{c.given(m)}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: kept %v, want %v; ran %v", name, got, want, p.ran)
		}
		want := message{ID: m.EventID.String(), At: now, Body: m.Payload}
		want.Signature = domain.Sign(erp.Secret, want.ID, now, m.Payload)
		if !reflect.DeepEqual(r.got, []message{want}) || !slices.Equal(r.urls, []string{erpURL}) {
			t.Errorf("%s: sent %+v to %v", name, r.got, r.urls)
		}
		if !reflect.DeepEqual(p.gave["GetTarget"], [][]any{{erp.ID, company}}) {
			t.Errorf("%s: read the webhook %v", name, p.gave["GetTarget"])
		}
	}
}

// TestSendWithoutTarget: a message to a webhook that was paused since, or that can't be
// read, is handed back.
func TestSendWithoutTarget(t *testing.T) {
	for name, change := range map[string]func(p *played){
		"paused": func(p *played) { p.finds["GetTarget"] = []any{store.GetTargetRow{Url: erpURL, Secret: erp.Secret}} },
		"unread": func(p *played) { p.fails["GetTarget"] = errDown },
	} {
		p, m, r := newPlayed(), claimed(1), &receiver{}
		w := p.sending(r)
		change(p)
		p.finds["ClaimMessagesByID"] = []any{m}
		p.fails["ReleaseMessages"] = errDown // which is logged
		if err := w.Deliver(t.Context(), []uuid.UUID{m.ID}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(r.got) > 0 || !reflect.DeepEqual(p.gave["ReleaseMessages"], [][]any{{[]uuid.UUID{m.ID}}}) {
			t.Errorf("%s: sent %v; released %v", name, r.got, p.gave["ReleaseMessages"])
		}
	}
}

func TestDeliverRefused(t *testing.T) {
	p := newPlayed()
	p.fails["ClaimMessagesByID"] = errDown
	if err := p.sending(&receiver{}).Deliver(t.Context(), []uuid.UUID{uuid.New()}); !errors.Is(err, errDown) {
		t.Errorf("when they can't be claimed: %v", err)
	}
	p, m := newPlayed(), claimed(1)
	p.finds["ClaimMessagesByID"], p.fails["MarkMessageDelivered"] = []any{m}, errDown
	if err := p.sending(&receiver{answers: answer{Status: 200}}).Deliver(t.Context(), nil); err != nil {
		t.Errorf("when how it went can't be stored: %v", err)
	}
}

// TestRun: the sender looks for what is due, batch after batch, and stops when the claim
// fails.
func TestRun(t *testing.T) {
	p, r := newPlayed(), &receiver{answers: answer{Status: 200}}
	w := p.sending(r)
	w.Run(t.Context())
	if p.sender.Kind != work.Webhooks || p.sender.Every != 10*time.Second {
		t.Errorf("runs as %+v", p.sender)
	}
	due := uuid.New()
	p.finds["DueMessages"] = []any{due}
	if ids, err := p.sender.Due(t.Context(), 7); err != nil || !slices.Equal(ids, []uuid.UUID{due}) ||
		!reflect.DeepEqual(p.gave["DueMessages"], [][]any{{int32(7)}}) {
		t.Errorf("due are %v, %v", ids, err)
	}
	p.batches["ClaimMessages"] = [][]any{{claimed(1), claimed(1)}, {claimed(1)}}
	p.sender.Send(t.Context())
	if len(r.got) != 3 || !reflect.DeepEqual(p.gave["ClaimMessages"], [][]any{{int32(20)}, {int32(20)}, {int32(20)}}) {
		t.Errorf("sent %d; claimed %v", len(r.got), p.gave["ClaimMessages"])
	}
	p.fails["ClaimMessages"] = errDown
	p.sender.Send(t.Context()) // which is logged
	if len(r.got) != 3 {
		t.Errorf("sent %d more", len(r.got)-3)
	}
}

// TestSendAll: eight go out at a time, and a worker told to stop finishes those on their
// way and hands back the rest.
func TestSendAll(t *testing.T) {
	for name, stopped := range map[string]bool{"until none is left": false, "until told to stop": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				p, r := newPlayed(), &receiver{answers: answer{Status: 200}, slow: time.Second}
				batch := make([]store.WebhookDelivery, 20)
				for i := range batch {
					batch[i] = claimed(1)
				}
				if stopped {
					time.AfterFunc(500*time.Millisecond, stop)
				}
				p.sending(r).sendAll(ctx, batch)
				sent, released := 20, 0
				if stopped {
					sent, released = 8, 12
				}
				back := 0
				for _, given := range p.gave["ReleaseMessages"] {
					ids, _ := given[0].([]uuid.UUID)
					back += len(ids)
				}
				if len(p.gave["MarkMessageDelivered"]) != sent || back != released || r.busy != 8 || r.broke {
					t.Errorf("delivered %d, released %d, %d at a time, cut short: %v",
						len(p.gave["MarkMessageDelivered"]), back, r.busy, r.broke)
				}
			})
		})
	}
}

func TestUpkeep(t *testing.T) {
	p := newPlayed()
	w := p.webhooks()
	if err := errors.Join(w.RequeueStuck(t.Context()), w.DeleteOld(t.Context())); err != nil {
		t.Error(err)
	}
	if got := p.gave["DeleteOldMessages"]; !reflect.DeepEqual(got, [][]any{{now.AddDate(0, 0, -30)}}) {
		t.Errorf("deleted those before %v", got)
	}
	p.fails["RequeueStuckMessages"], p.fails["DeleteOldMessages"] = errDown, errDown
	for i, err := range []error{w.RequeueStuck(t.Context()), w.DeleteOld(t.Context())} {
		if !errors.Is(err, errDown) {
			t.Error(strconv.Itoa(i), err)
		}
	}
}
