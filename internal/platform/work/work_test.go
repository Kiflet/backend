package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

var errAway = errors.New("away")

// queue is RabbitMQ, as far as these tests need it.
type queue struct {
	kinds     []Kind
	waiting   int
	depthErr  error
	err       error
	published []uuid.UUID
}

func (q *queue) Has(k Kind) bool { return slices.Contains(q.kinds, k) }

func (q *queue) Publish(ctx context.Context, _ Kind, ids []uuid.UUID) error {
	if err := errors.Join(q.err, ctx.Err()); err != nil {
		return err
	}
	q.published = append(q.published, ids...)
	return nil
}

func (q *queue) Ready(context.Context, Kind) (int, error) { return q.waiting, q.depthErr }

// others are the worker processes, told through Postgres.
type others struct {
	told []string
	err  error
}

func (o *others) Exec(ctx context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	if err := errors.Join(o.err, ctx.Err()); err != nil {
		return pgconn.CommandTag{}, err
	}
	o.told = append(o.told, args[0].(string)+" "+args[1].(string))
	return pgconn.CommandTag{}, nil
}

func logTo(w *bytes.Buffer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }

// woken says whether a sender would look now, and lets it.
func woken(h *Handoff, k Kind) bool {
	select {
	case <-h.woken[k]:
		return true
	default:
		return false
	}
}

func TestGive(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	for name, tt := range map[string]struct {
		queue     *queue
		ids       []uuid.UUID
		published int
		wakes     bool
		logs      string
	}{
		"through RabbitMQ":                  {&queue{kinds: []Kind{Texts}}, ids, 2, false, ""},
		"RabbitMQ away: the sweeper has it": {&queue{kinds: []Kind{Texts}, err: errAway}, ids, 0, true, "the sweeper will"},
		"nothing to name":                   {&queue{kinds: []Kind{Texts}}, nil, 0, true, ""},
		"a kind that doesn't go through it": {&queue{kinds: []Kind{Mail}}, ids, 0, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			elsewhere := &others{}
			h := New(tt.queue, elsewhere, logTo(&log))
			// Whoever queued it has gone.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			h.Give(ctx, Texts, tt.ids)

			if len(tt.queue.published) != tt.published {
				t.Errorf("%d published, want %d", len(tt.queue.published), tt.published)
			}
			if got := woken(h, Texts); got != tt.wakes {
				t.Errorf("the sender woken: %v, want %v", got, tt.wakes)
			}
			if got := slices.Equal(elsewhere.told, []string{"kiflet_work sms"}); got != tt.wakes {
				t.Errorf("the other processes were told %q", elsewhere.told)
			}
			if !strings.Contains(log.String(), tt.logs) || (tt.logs == "" && log.Len() > 0) {
				t.Errorf("logged %q, want %q", log.String(), tt.logs)
			}
		})
	}
}

func TestWake(t *testing.T) {
	var log bytes.Buffer
	h := New(nil, nil, logTo(&log))
	h.Wake(t.Context(), Mail)
	h.Wake(t.Context(), Mail) // before it looked: once is enough
	if !woken(h, Mail) || woken(h, Mail) || woken(h, Webhooks) {
		t.Error("want the email's sender woken, once, and no other")
	}
	h.WakeHere("letters") // from a later version, perhaps
	h.WakeAllHere()
	for _, k := range []Kind{Texts, Codes, Mail, Webhooks} {
		if !woken(h, k) {
			t.Errorf("all woken, but not %s", k)
		}
	}

	h = New(nil, &others{err: errAway}, logTo(&log))
	h.Wake(t.Context(), Mail)
	if !strings.Contains(log.String(), "wake the workers") {
		t.Errorf("workers that couldn't be told: logged %q", log.String())
	}
}

// TestRun: a sender looks as it starts, when it is woken, and every so often.
func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New(nil, nil, slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		var looks atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.Run(ctx, Sender{Kind: Texts, Every: 5 * time.Second, Send: func(context.Context) { looks.Add(1) }})
		}()
		check := func(when string, want int32) {
			t.Helper()
			synctest.Wait()
			if got := looks.Load(); got != want {
				t.Errorf("%s: it has looked %d times, want %d", when, got, want)
			}
		}
		check("at the start", 1)
		h.WakeHere(Codes)
		check("another sender woken", 1)
		h.WakeHere(Texts)
		check("woken", 2)
		time.Sleep(5 * time.Second)
		check("five seconds in", 3)
		cancel()
		<-done
	})
}

// TestRunThroughRabbitMQ: the sender publishes what is due instead of sending
// it, and only when the workers have nothing waiting.
func TestRunThroughRabbitMQ(t *testing.T) {
	due := []uuid.UUID{uuid.New()}
	for name, tt := range map[string]struct {
		queue     queue
		due       []uuid.UUID
		dueErr    error
		stopped   bool
		published int
		logs      string
	}{
		"rows due":           {queue: queue{}, due: due, published: 1},
		"none due":           {queue: queue{}},
		"the workers behind": {queue: queue{waiting: 3}, due: due},
		"RabbitMQ away":      {queue: queue{depthErr: errAway}, due: due, logs: "queue depth"},
		"it won't take them": {queue: queue{err: errAway}, due: due, logs: "msg=sweep"},
		"the database away":  {queue: queue{}, dueErr: errAway, logs: "msg=sweep"},
		"told to stop":       {queue: queue{}, dueErr: errAway, stopped: true},
		"stopped earlier":    {queue: queue{depthErr: errAway}, stopped: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log bytes.Buffer
				q := &tt.queue
				q.kinds = []Kind{Webhooks}
				h := New(q, nil, logTo(&log))
				ctx, cancel := context.WithCancel(t.Context())
				if tt.stopped {
					cancel()
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					h.Run(ctx, Sender{
						Kind: Webhooks, Every: time.Hour,
						Send: func(context.Context) { t.Error("sent in process") },
						Due: func(_ context.Context, most int32) ([]uuid.UUID, error) {
							if most != sweepBatch {
								t.Errorf("asked for %d rows, want %d", most, sweepBatch)
							}
							return tt.due, tt.dueErr
						},
					})
				}()
				synctest.Wait()
				cancel()
				<-done
				if len(q.published) != tt.published {
					t.Errorf("%d published, want %d", len(q.published), tt.published)
				}
				if !strings.Contains(log.String(), tt.logs) || (tt.logs == "" && log.Len() > 0) {
					t.Errorf("logged %q, want %q", log.String(), tt.logs)
				}
			})
		})
	}
}
