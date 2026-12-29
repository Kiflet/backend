package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/pkg/sms"
)

// gateway plays the SMS provider.
type gateway struct {
	id    string
	fails error
	// during runs while a text is being sent.
	during func()

	mu   sync.Mutex
	sent []string // the bodies, in order
}

func (*gateway) Name() string { return "played" }

func (g *gateway) Send(ctx context.Context, _, body string, _ sms.MessageType) (string, error) {
	if g.during != nil {
		g.during()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = append(g.sent, body)
	return g.id, errors.Join(g.fails, ctx.Err())
}

func playedTexts(d *fakeDB, g *gateway, log *slog.Logger) *Texts {
	return &Texts{q: store.New(d), provider: g, now: clock, log: log}
}

func textFor(purpose notify.Purpose, tries int32, written time.Time) store.SmsMessage {
	return store.SmsMessage{
		ID: uuid.New(), Phone: "0911223344", Body: "Hello", Purpose: string(purpose), Sensitive: purpose.Secret(),
		Attempts: tries, CreatedAt: written,
	}
}

func TestSendText(t *testing.T) {
	down, rejected := errors.New("connection refused"), fmt.Errorf("%w: no such number", sms.ErrRejected)
	long := errors.New(strings.Repeat("ሀ", 400))
	for name, tt := range map[string]struct {
		text     store.SmsMessage
		optedOut bool
		fails    error
		tried    bool
		want     string // the query that stores what became of it
		with     []any
	}{
		"taken": {textFor(notify.CustomerUpdate, 1, now), false, nil, true, "MarkTextSent", []any{"played"}},
		"to a phone that opted out": {
			textFor(notify.CustomerUpdate, 1, now), true, nil, false, "EndText", []any{"skipped", "recipient opted out"},
		},
		"a password to one that did": {textFor(notify.Credential, 1, now), true, nil, true, "MarkTextSent", nil},
		"the provider is down": {
			textFor(notify.CustomerUpdate, 2, now), false, down, true, "RetryText",
			[]any{"connection refused", now.Add(5 * time.Minute)},
		},
		"it is down for the last time": {
			textFor(notify.CustomerUpdate, 4, now), false, down, true, "EndText", []any{"failed", "connection refused"},
		},
		"the provider won't have it": {
			textFor(notify.CustomerUpdate, 1, now), false, rejected, true, "EndText",
			[]any{"failed", "rejected by the SMS provider: " + rejected.Error()},
		},
		"a long error": {
			textFor(notify.CustomerUpdate, 1, now), false, long, true, "RetryText", []any{strings.Repeat("ሀ", 300)},
		},
		"a code that expired": {
			textFor(notify.Code, 1, now.Add(-identity.CodeTTL)), false, nil, false, "EndText",
			[]any{"failed", "the code expired before it could be sent"},
		},
		"a code that would by the next try": {
			textFor(notify.Code, 1, now.Add(time.Minute-identity.CodeTTL)), false, down, true, "EndText",
			[]any{"failed", "the code would expire before another try: connection refused"},
		},
		"a code with time for another try": {
			textFor(notify.Code, 1, now), false, down, true, "RetryText", []any{now.Add(time.Minute)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, g := &fakeDB{optedOut: tt.optedOut}, &gateway{fails: tt.fails}
			ctx, stop := context.WithCancel(t.Context())
			stop() // a worker told to stop sees the text in hand through
			playedTexts(d, g, slog.New(slog.DiscardHandler)).send(ctx, tt.text)
			if tried := len(g.sent) == 1; tried != tt.tried {
				t.Errorf("tried: %v, want %v", tried, tt.tried)
			}
			last := d.runs[len(d.runs)-1]
			if last.query != tt.want {
				t.Fatalf("it ran %v, want %s last", d.ran(), tt.want)
			}
			for _, v := range append(tt.with, tt.text.ID) {
				if !last.given(v) {
					t.Errorf("%s wasn't given %v, but %v", last.query, v, last.args)
				}
			}
		})
	}
}

// TestSentTextIsStored: the provider's name for a text is kept, and reports
// that came first are applied; a name it gave before is let go of.
func TestSentTextIsStored(t *testing.T) {
	down := errors.New("the database is down")
	for name, tt := range map[string]struct {
		fails map[string]error
		want  []string
		logs  string
	}{
		"with its name": {nil, []string{"MarkTextSent", "ApplyEarlyTextReports"}, ""},
		"with a name given before": {
			map[string]error{"MarkTextSent": &pgconn.PgError{Code: uniqueViolation}},
			[]string{"MarkTextSent", "MarkTextSent"}, "reused",
		},
		"not at all": {map[string]error{"MarkTextSent": down}, []string{"MarkTextSent"}, down.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			d := &fakeDB{fails: tt.fails}
			playedTexts(d, &gateway{id: "SMS-1"}, slog.New(slog.NewTextHandler(&logs, nil))).
				send(t.Context(), textFor(notify.Credential, 1, now))
			if !slices.Equal(d.ran(), tt.want) {
				t.Errorf("it ran %v, want %v", d.ran(), tt.want)
			}
			if named := d.runs[len(d.runs)-1].given("SMS-1"); tt.logs == "reused" && named {
				t.Error("the second try gave the same name")
			}
			if (logs.Len() > 0) != (tt.logs != "") || !strings.Contains(logs.String(), tt.logs) {
				t.Errorf("logged %q, want %q", logs.String(), tt.logs)
			}
		})
	}
}

// TestSendAllTexts: those to one phone go in the order they were written. Told
// to stop, a worker hands back what it hasn't begun.
func TestSendAllTexts(t *testing.T) {
	text := func(phone, body string, minute int) store.SmsMessage {
		m := textFor(notify.CustomerUpdate, 1, now.Add(time.Duration(minute)*time.Minute))
		m.Phone, m.Body = phone, body
		return m
	}
	batch := []store.SmsMessage{text("a", "third", 3), text("b", "other", 0), text("a", "first", 1), text("a", "second", 2)}

	d, g := &fakeDB{}, &gateway{}
	one := playedTexts(d, g, slog.New(slog.DiscardHandler))
	for _, texts := range byPhone(batch) {
		one.sendAll(t.Context(), texts)
	}
	if want := []string{"other", "first", "second", "third"}; !slices.Equal(g.sent, want) {
		t.Errorf("sent %v, want %v", g.sent, want)
	}

	ctx, stop := context.WithCancel(t.Context())
	d, g = &fakeDB{}, &gateway{during: stop}
	playedTexts(d, g, slog.New(slog.DiscardHandler)).sendAll(ctx, byPhone(batch)[1])
	if !slices.Equal(g.sent, []string{"first"}) {
		t.Errorf("a worker told to stop sent %v", g.sent)
	}
	last := d.runs[len(d.runs)-1]
	ids, ok := last.args[0].([]uuid.UUID)
	if last.query != "ReleaseTexts" || !ok || !slices.Equal(ids, []uuid.UUID{batch[3].ID, batch[0].ID}) {
		t.Errorf("handed back: %v", last)
	}
}

// TestSendDue: batch after batch is claimed until none is left, or the claim
// fails, or the worker is told to stop.
func TestSendDue(t *testing.T) {
	down := errors.New("the database is down")
	for name, tt := range map[string]struct {
		batches [][]int
		fails   error
		stopAt  int
		want    []int
	}{
		"until none is left":    {[][]int{{1, 2}, {3}}, nil, 0, []int{1, 2, 3}},
		"until the claim fails": {[][]int{{1}}, down, 0, []int{1}},
		"until told to stop":    {[][]int{{1, 2}, {3}}, nil, 2, []int{1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var sent []int
			err := sendDue(ctx, func(context.Context) ([]int, error) {
				if len(tt.batches) == 0 {
					return nil, tt.fails
				}
				next := tt.batches[0]
				tt.batches = tt.batches[1:]
				return next, nil
			}, func(_ context.Context, batch []int) {
				sent = append(sent, batch...)
				if slices.Contains(batch, tt.stopAt) {
					stop()
				}
			})
			if !errors.Is(err, tt.fails) || !slices.Equal(sent, tt.want) {
				t.Errorf("sent %v, %v; want %v, %v", sent, err, tt.want, tt.fails)
			}
		})
	}
}
