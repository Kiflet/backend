package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/messaging"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/push"
)

// expo plays the pushes' provider.
type expo struct {
	fails   error
	tickets []push.Ticket
	sent    []push.Message
}

func (*expo) Name() string { return "played" }

func (e *expo) Send(_ context.Context, m []push.Message) ([]push.Ticket, error) {
	e.sent = append(e.sent, m...)
	return e.tickets, e.fails
}

func (e *expo) Receipts(context.Context, []string) (map[string]error, error) { return nil, e.fails }

// board plays shipments: one load, or a fault.
type board struct {
	load  shipments.Shipment
	fails error
}

func (b board) Get(context.Context, database.Conn, uuid.UUID, uuid.UUID) (shipments.Shipment, error) {
	return b.load, b.fails
}

func playedPushes(d *fakeDB, e push.Sender, log *slog.Logger) *Pushes {
	return &Pushes{q: store.New(d), sender: e, zone: time.UTC, now: clock, log: log}
}

func broadcast(t *testing.T, at time.Time, drivers ...string) notify.Event {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"broadcast_id": uuid.New(), "driver_ids": drivers})
	if err != nil {
		t.Fatal(err)
	}
	return notify.Event{Type: messaging.BroadcastSent, TenantID: uuid.NewString(), OccurredAt: at, Payload: raw}
}

// TestTellWhenDown: only the events that mean something to a driver are tried
// again. What is sent, and to which phones, is tested on Postgres
// (tests/integration).
func TestTellWhenDown(t *testing.T) {
	driver := uuid.NewString()
	unreadable, unowned := broadcast(t, now, "abebe"), broadcast(t, now, driver)
	unowned.TenantID = "abay"
	var logs bytes.Buffer
	errs := playedPushes(&fakeDB{}, &expo{}, slog.New(slog.NewTextHandler(&logs, nil))).Tell(t.Context(), []notify.Event{
		{Type: "tenant.created", TenantID: uuid.NewString()}, broadcast(t, now, driver),
		broadcast(t, now.Add(-2*time.Hour), driver), unreadable, unowned, broadcast(t, time.Time{}, driver),
	})
	for i, again := range []bool{false, true, false, false, false, true} {
		if (errs[i] != nil) != again {
			t.Errorf("event %d: %v, want it tried again: %v", i, errs[i], again)
		}
	}
	if n := strings.Count(logs.String(), "an event no push could be made of"); n != 2 {
		t.Errorf("%d events logged as unreadable, want 2: %s", n, logs.String())
	}
}

func TestTellNoOne(t *testing.T) {
	d := &fakeDB{}
	for name, e := range map[string]push.Sender{"no provider": nil, "no news": &expo{}} {
		errs := playedPushes(d, e, slog.New(slog.DiscardHandler)).
			Tell(t.Context(), []notify.Event{{Type: "tenant.created", TenantID: uuid.NewString()}})
		if len(errs) != 1 || errs[0] != nil || len(d.runs) > 0 {
			t.Errorf("%s: %v, and it ran %v", name, errs, d.ran())
		}
	}
}

// TestWritePush: a push is written for a driver and a load that are still
// there, and still each other's.
func TestWritePush(t *testing.T) {
	down := errors.New("the database is down")
	driver := identity.User{ID: uuid.New(), Language: new("am")}
	theirs := shipments.Shipment{ID: uuid.New(), DriverID: &driver.ID, Status: "assigned"}
	known := staff{people: map[uuid.UUID]identity.User{driver.ID: driver}}
	assigned := domain.Notice{
		Driver: driver.ID, Kind: notify.PushAssigned, Load: theirs.ID, Number: "ET-20261119-7K3M9QX2PA", About: "7",
	}
	lost, message := assigned, domain.Notice{Driver: driver.ID, Kind: notify.PushMessage, About: "9"}
	lost.Kind, lost.Reason = notify.PushCancelled, "reassigned"
	for name, tt := range map[string]struct {
		n       domain.Notice
		drivers staff
		loads   board
		written bool
		tag     string
		data    map[string]string
		err     error
	}{
		"a new load": {assigned, known, board{load: theirs}, true, "load:7",
			map[string]string{"type": "load_assigned", "load_id": theirs.ID.String(), "ref": "X2PA"}, nil},
		"a load taken": {lost, known, board{}, true, "load:7",
			map[string]string{"type": "load_cancelled", "load_id": theirs.ID.String(), "ref": "X2PA", "reason": "reassigned"}, nil},
		"a message to all":       {message, known, board{fails: down}, true, "message:9", map[string]string{"type": "message"}, nil},
		"a driver who is gone":   {assigned, staff{}, board{load: theirs}, false, "", nil, nil},
		"a load that is gone":    {assigned, known, board{fails: shipments.ErrNoShipment}, false, "", nil, nil},
		"another's load by now":  {assigned, known, board{}, false, "", nil, nil},
		"the driver isn't found": {assigned, staff{fails: down}, board{load: theirs}, false, "", nil, down},
		"the load isn't found":   {assigned, known, board{fails: down}, false, "", nil, down},
	} {
		p := playedPushes(&fakeDB{}, &expo{}, slog.New(slog.DiscardHandler))
		p.drivers, p.loads = tt.drivers, tt.loads
		m, written, err := p.write(t.Context(), news{Notice: tt.n, company: uuid.New()})
		if written != tt.written || !errors.Is(err, tt.err) || m.Tag != tt.tag || len(m.Data) != len(tt.data) {
			t.Errorf("%s: %+v, %v, %v", name, m, written, err)
		}
		for key, want := range tt.data {
			if m.Data[key] != want {
				t.Errorf("%s: %s is %q, want %q", name, key, m.Data[key], want)
			}
		}
		if written && (m.Title == "" || m.Body == "" || strings.HasPrefix(m.Title, "New load")) {
			t.Errorf("%s: it says %q, %q, want it in Amharic", name, m.Title, m.Body)
		}
	}
}

// TestSendPushes: what is kept of Expo's answer for each phone.
func TestSendPushes(t *testing.T) {
	down := errors.New("the database is down")
	batch := []outgoing{
		{push.Message{To: "gone"}, 0}, {push.Message{To: "refused"}, 0}, {push.Message{To: "sent"}, 1}, {push.Message{To: "mock"}, 1},
	}
	e := &expo{tickets: []push.Ticket{{Err: push.ErrGone}, {Err: errors.New("too long")}, {ID: "ticket"}, {}}}
	var logs bytes.Buffer
	d := &fakeDB{fails: map[string]error{"DropTokens": down, "KeepTickets": down}}
	if err := playedPushes(d, e, slog.New(slog.NewTextHandler(&logs, nil))).send(t.Context(), batch); err != nil {
		t.Errorf("pushes Expo took: %v", err)
	}
	if ran := d.ran(); len(ran) != 2 || ran[0] != "DropTokens" || ran[1] != "KeepTickets" {
		t.Errorf("it ran %v", ran)
	}
	for _, want := range []string{"a push was refused", "let go of push tokens", "keep the pushes' tickets"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("%q isn't logged: %s", want, logs.String())
		}
	}
	away := &expo{fails: errors.New("expo is away")}
	if err := playedPushes(&fakeDB{}, away, slog.New(slog.DiscardHandler)).send(t.Context(), batch); !errors.Is(err, away.fails) {
		t.Errorf("Expo away: %v", err)
	}
}

// TestSettleReceipts: phones without the app are let go, and refusals are
// logged once for each reason.
func TestSettleReceipts(t *testing.T) {
	var logs bytes.Buffer
	d := &fakeDB{}
	refused := errors.New("bad credentials")
	playedPushes(d, &expo{}, slog.New(slog.NewTextHandler(&logs, nil))).settle(t.Context(), []store.TicketsBeforeRow{
		{Token: "a", TicketID: "1"}, {Token: "b", TicketID: "2"}, {Token: "c", TicketID: "3"}, {Token: "d", TicketID: "4"},
	}, map[string]error{"1": push.ErrGone, "2": refused, "3": refused})
	if ran := d.ran(); len(ran) != 1 || ran[0] != "DropTokens" {
		t.Errorf("it ran %v", ran)
	}
	if got := logs.String(); strings.Count(got, "Google or Apple refused pushes") != 1 || !strings.Contains(got, "pushes=2") {
		t.Errorf("logged %s", got)
	}
}
