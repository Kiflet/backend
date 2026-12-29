package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// office plays what the inbox asks of the other modules: one driver, with one
// load. Each answer can fail.
type office struct {
	person                     identity.User
	noPerson, noLoads, refuses error
}

func (o office) ByPhone(context.Context, database.Conn, string) (identity.User, error) {
	return o.person, o.noPerson
}

func (o office) ActiveForDriver(
	context.Context, database.Conn, shipments.DriverShipments,
) ([]shipments.Shipment, error) {
	return []shipments.Shipment{{ID: uuid.New(), TrackingNumber: "ET-20261028-7K3M9QX2PA"}}, o.noLoads
}

func (o office) Change(
	context.Context, identity.Actor, uuid.UUID, versions.Expected, shipments.StatusChange,
) (shipments.Shipment, error) {
	return shipments.Shipment{}, o.refuses
}

// TestReceive: how far a text gets, by who sent it and what fails. A fault of
// ours is returned, so that the provider sends the text again. What a report
// does, and the answers, are tested through the API (tests/integration).
func TestReceive(t *testing.T) {
	down := errors.New("the database is down")
	driver := identity.User{ID: uuid.New(), TenantID: uuid.New(), Role: "driver", IsActive: true}
	former, dispatcher := driver, driver
	former.IsActive, dispatcher.Role = false, "dispatcher"
	const (
		record, file = "RecordReceivedText", "FileReceivedText"
		report       = "ET X2PA 3"
	)
	for name, tt := range map[string]struct {
		body    string
		office  office
		fails   map[string]error
		outcome string
		err     error
		ran     []string
	}{
		"not recorded": {report, office{person: driver}, map[string]error{record: down}, "", down, []string{record}},
		"received before": {
			report, office{person: driver}, map[string]error{record: pgx.ErrNoRows}, "duplicate", nil, []string{record},
		},
		"STOP":            {"stop", office{}, nil, "opted_out", nil, []string{record, "OptOut"}},
		"START":           {"start", office{}, nil, "opted_in", nil, []string{record, "OptIn"}},
		"a stranger":      {report, office{noPerson: identity.ErrNoUser}, nil, "unknown_sender", nil, []string{record}},
		"a former driver": {report, office{person: former}, nil, "unknown_sender", nil, []string{record}},
		"a dispatcher":    {report, office{person: dispatcher}, nil, "unknown_sender", nil, []string{record}},
		"who it is":       {report, office{noPerson: down}, nil, "", down, []string{record}},
		"their loads":     {report, office{person: driver, noLoads: down}, nil, "", down, []string{record, file}},
		"moving the load": {report, office{person: driver, refuses: down}, nil, "", down, []string{record, file, file}},
		"their replies": {
			"hello", office{person: driver}, map[string]error{"CountRepliesSince": down}, "", down,
			[]string{record, file, "CountRepliesSince"},
		},
	} {
		d := &fakeDB{fails: tt.fails}
		got, err := playedInbox(d, tt.office, slog.New(slog.DiscardHandler)).
			Receive(t.Context(), notify.ReceivedText{From: "0911223344", Body: tt.body})
		if !errors.Is(err, tt.err) || got.Outcome != tt.outcome {
			t.Errorf("%s: %q, %v; want %q, %v", name, got.Outcome, err, tt.outcome, tt.err)
		}
		if !slices.Equal(d.ran(), tt.ran) {
			t.Errorf("%s: it ran %v, want %v", name, d.ran(), tt.ran)
		}
	}
}

// TestReceiveUnfiled: a text that can't be put in the company's log is still
// acted on.
func TestReceiveUnfiled(t *testing.T) {
	var logs bytes.Buffer
	d := &fakeDB{fails: map[string]error{"FileReceivedText": errors.New("the database is down")}}
	refuses := errors.New("asked")
	_, err := playedInbox(d, office{
		person: identity.User{Role: "driver", IsActive: true}, refuses: refuses,
	}, slog.New(slog.NewTextHandler(&logs, nil))).
		Receive(t.Context(), notify.ReceivedText{From: "0911223344", Body: "3"})
	if !errors.Is(err, refuses) || !strings.Contains(logs.String(), "file a received text") {
		t.Errorf("it returned %v and logged %q", err, logs.String())
	}
}

func playedInbox(d *fakeDB, o office, log *slog.Logger) *Inbox {
	return &Inbox{
		q: store.New(d), texts: playedTexts(d, &gateway{}, log), people: o, loads: o, moves: o, now: clock, log: log,
	}
}
