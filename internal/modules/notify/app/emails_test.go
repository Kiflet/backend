package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/mail"
)

// post plays the mail server.
type post struct {
	fails  error
	during func()
	sent   []mail.Message
}

func (*post) Name() string { return "played" }

func (p *post) Send(ctx context.Context, m mail.Message) error {
	if p.during != nil {
		p.during()
	}
	p.sent = append(p.sent, m)
	return errors.Join(p.fails, ctx.Err())
}

func playedEmails(d *fakeDB, p *post, log *slog.Logger) *Emails {
	return &Emails{q: store.New(d), sender: p, appName: "Kiflet", now: clock, log: log}
}

func TestSendEmail(t *testing.T) {
	down := errors.New("connection refused")
	for name, tt := range map[string]struct {
		tries  int32
		fails  error
		stores error
		want   string
		with   []any
		logs   string
	}{
		"taken":                        {1, nil, nil, "MarkEmailSent", []any{"played"}, ""},
		"the server is down":           {2, down, nil, "RetryEmail", []any{"connection refused", now.Add(10 * time.Minute)}, ""},
		"it is down for the last time": {5, down, nil, "MarkEmailFailed", []any{"connection refused"}, "failed for good"},
		"taken, and not stored":        {1, nil, down, "MarkEmailSent", nil, "store what became"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			d, p := &fakeDB{fails: map[string]error{tt.want: tt.stores}}, &post{fails: tt.fails}
			ctx, stop := context.WithCancel(t.Context())
			stop()
			m := store.Email{ID: uuid.New(), ToAddress: "abebe@example.com", Subject: "Hi", Body: "Hello", Attempts: tt.tries}
			playedEmails(d, p, slog.New(slog.NewTextHandler(&logs, nil))).send(ctx, m)
			if want := []mail.Message{{To: m.ToAddress, Subject: m.Subject, Text: m.Body}}; !slices.Equal(p.sent, want) {
				t.Errorf("sent %v, want %v", p.sent, want)
			}
			if !slices.Equal(d.ran(), []string{tt.want}) {
				t.Fatalf("it ran %v, want %s", d.ran(), tt.want)
			}
			for _, v := range append(tt.with, m.ID) {
				if !d.runs[0].given(v) {
					t.Errorf("%s wasn't given %v, but %v", tt.want, v, d.runs[0].args)
				}
			}
			if (logs.Len() > 0) != (tt.logs != "") || !strings.Contains(logs.String(), tt.logs) {
				t.Errorf("logged %q, want %q", logs.String(), tt.logs)
			}
		})
	}
}

// TestStopSendingEmail: a worker told to stop finishes the email on its way
// and hands back the rest. If that fails, they go when their lease ends.
func TestStopSendingEmail(t *testing.T) {
	batch := []store.Email{{ID: uuid.New(), Subject: "one"}, {ID: uuid.New(), Subject: "two"}, {ID: uuid.New(), Subject: "three"}}
	var logs bytes.Buffer
	ctx, stop := context.WithCancel(t.Context())
	d, p := &fakeDB{fails: map[string]error{"ReleaseEmails": errors.New("the database is down")}}, &post{during: stop}
	playedEmails(d, p, slog.New(slog.NewTextHandler(&logs, nil))).sendAll(ctx, batch)
	if len(p.sent) != 1 || !slices.Equal(d.ran(), []string{"MarkEmailSent", "ReleaseEmails"}) {
		t.Fatalf("sent %d, ran %v", len(p.sent), d.ran())
	}
	if ids, ok := d.runs[1].args[0].([]uuid.UUID); !ok || !slices.Equal(ids, []uuid.UUID{batch[1].ID, batch[2].ID}) {
		t.Errorf("handed back %v", d.runs[1].args)
	}
	if !strings.Contains(logs.String(), "hand back claimed email") {
		t.Errorf("logged %q", logs.String())
	}
}

// TestQueueEmailLogsWhatFails: the change an email is about goes on without it.
func TestQueueEmailLogsWhatFails(t *testing.T) {
	for name, tt := range map[string]struct {
		to   string
		ran  []string
		logs string
	}{
		"an address that isn't one": {"nobody", nil, "invalid address"},
		"the database is down":      {"Abebe <abebe@example.com>", []string{"QueueEmail"}, "the database is down"},
	} {
		var logs bytes.Buffer
		d := &fakeDB{fails: map[string]error{"QueueEmail": errors.New("the database is down")}}
		playedEmails(d, &post{}, slog.New(slog.NewTextHandler(&logs, nil))).
			Queue(t.Context(), &database.Tx{Conn: d}, notify.Email{To: tt.to, Name: "Abebe Bikila", Purpose: notify.EmailInvoice})
		if !slices.Equal(d.ran(), tt.ran) && len(d.ran())+len(tt.ran) > 0 {
			t.Errorf("%s: it ran %v, want %v", name, d.ran(), tt.ran)
		}
		if !strings.Contains(logs.String(), tt.logs) || !strings.Contains(logs.String(), "purpose=invoice") {
			t.Errorf("%s: logged %q, want %q", name, logs.String(), tt.logs)
		}
	}
}
