package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/modules/tracking/store"
)

var (
	company = uuid.New()
	abebe   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Abebe Kebede", Role: "driver"}
	load    = uuid.New()
)

// fix is one of the load's, some minutes ago.
func fix(ago int, lat float64) tracking.Fix {
	return tracking.Fix{ClientID: uuid.NewString(), ShipmentID: load, Lat: lat, Lng: 39, RecordedAt: now.Add(-time.Duration(ago) * time.Minute)}
}

// sent is what the driver's phone sends: two fixes that can be, and one of each kind
// that is passed over.
func sent() tracking.Sent {
	others := fix(1, 9)
	others.ShipmentID = uuid.New()
	return tracking.Sent{
		DeviceID: "phone-1", Fixes: []tracking.Fix{fix(2, 9.01), others, fix(-10, 9), fix(1, 9.02)},
		Carried: map[uuid.UUID]bool{load: true},
	}
}

func TestTakeThroughTheQueue(t *testing.T) {
	p, s := nothing(), sent()
	if n := p.positions(p.live(), p).Take(t.Context(), abebe, s); n != 2 {
		t.Fatalf("%d taken, want 2", n)
	}
	if len(p.queued) != 1 || len(p.gave) != 0 {
		t.Fatalf("queued %+v, and asked the database %v", p.queued, p.gave)
	}
	b := p.queued[0]
	if b.TenantID != company || b.DriverID != abebe.UserID || b.DriverName != "Abebe Kebede" || b.DeviceID != "phone-1" ||
		!slices.Equal(b.Fixes, []tracking.Fix{s.Fixes[0], s.Fixes[3]}) {
		t.Errorf("queued %+v", b)
	}

	// Nothing that can be: nobody is asked for anything.
	p = nothing()
	s.Carried = nil
	if n := p.positions(p.live(), p).Take(t.Context(), abebe, s); n != 0 || len(p.queued) != 0 || len(p.gave) != 0 {
		t.Errorf("%d taken of a load that isn't theirs: queued %+v, stored %v", n, p.queued, p.gave)
	}
}

func TestTakeAtOnce(t *testing.T) {
	p := nothing()
	if n := p.positions(p.live(), nil).Take(t.Context(), abebe, sent()); n != 2 || len(p.gave["CreateTrackingEvents"]) != 1 || p.log.Len() != 0 {
		t.Errorf("without RabbitMQ: %d taken, stored %d times, logged %q", n, len(p.gave["CreateTrackingEvents"]), p.log.String())
	}
	// When RabbitMQ can't take them they are stored here instead.
	p = nothing()
	p.fails["Enqueue"] = errDown
	if n := p.positions(p.live(), p).Take(t.Context(), abebe, sent()); n != 2 || len(p.gave["CreateTrackingEvents"]) != 1 || !strings.Contains(p.log.String(), "level=WARN") {
		t.Errorf("RabbitMQ is down: %d taken, stored %d times, logged %q", n, len(p.gave["CreateTrackingEvents"]), p.log.String())
	}
	// What isn't stored isn't counted, so that the phone sends it again.
	p.fails["CreateTrackingEvents"] = errDown
	if n := p.positions(p.live(), p).Take(t.Context(), abebe, sent()); n != 0 || !strings.Contains(p.log.String(), "level=ERROR") {
		t.Errorf("Postgres is down too: %d taken, logged %q", n, p.log.String())
	}
}

// Of a driver's batches the newest fix is where they are, whichever came first. A
// driver whose newest is older than what is known doesn't move, and the dashboards are
// told of those who did.
func TestStore(t *testing.T) {
	p := nothing()
	hana := identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Hana Girma"}
	newest := fix(1, 9.02)
	newest.Speed, newest.Battery, newest.Accuracy, newest.Heading = new(61.5), new(80), new(12.0), new(90.0)
	batches := []tracking.Batch{
		{TenantID: company, DriverID: abebe.UserID, DriverName: abebe.Name, Fixes: []tracking.Fix{newest}},
		{TenantID: hana.TenantID, DriverID: hana.UserID, DriverName: hana.Name, Fixes: []tracking.Fix{fix(60, 8)}},
		{TenantID: company, DriverID: abebe.UserID, DriverName: abebe.Name, Fixes: []tracking.Fix{fix(3, 9.0201)}},
	}
	p.finds["LockDriverPositions"] = []any{
		store.LockDriverPositionsRow{DriverID: hana.UserID, RecordedAt: now, StandingLat: 9, StandingLng: 39, StandingSince: now},
	}
	p.finds["SetDriverPositions"] = []any{struct{ ID uuid.UUID }{abebe.UserID}}
	l := p.live()
	if errs := p.positions(l, nil).Store(t.Context(), batches); !slices.Equal(errs, []error{nil, nil, nil}) || p.commits != 1 {
		t.Fatalf("%v, in %d transactions", errs, p.commits)
	}

	// By their places in the query: the numbers a fix doesn't have are -1.
	in := p.gave["CreateTrackingEvents"][0]
	if got := in[0].([]uuid.UUID); !slices.Equal(got, []uuid.UUID{company, hana.TenantID, company}) {
		t.Errorf("the fixes are of %v", got)
	}
	if got := in[5].([]float32); !slices.Equal(got, []float32{12, -1, -1}) {
		t.Errorf("their accuracies are %v", got)
	}
	if speeds, headings, batteries := in[6].([]float32), in[7].([]float32), in[8].([]int16); !slices.Equal(speeds, []float32{61.5, -1, -1}) ||
		!slices.Equal(headings, []float32{90, -1, -1}) || !slices.Equal(batteries, []int16{80, -1, -1}) {
		t.Errorf("their speeds, headings and batteries are %v, %v and %v", speeds, headings, batteries)
	}
	at := p.gave["SetDriverPositions"][0]
	if drivers := at[0].([]uuid.UUID); !slices.Equal(drivers, []uuid.UUID{abebe.UserID}) {
		t.Fatalf("%v moved", drivers)
	}
	// Standing 11 m from where they are, since the fix before.
	if lat, lat0, since := at[3].([]float64), at[8].([]float64), at[9].([]time.Time); lat[0] != 9.02 || lat0[0] != 9.0201 || !since[0].Equal(now.Add(-3*time.Minute)) {
		t.Errorf("at %v, standing at %v since %v", lat, lat0, since)
	}

	if len(p.told) != 0 {
		t.Error("the dashboards were told before the update was due")
	}
	l.Publish(t.Context())
	if told := p.told[company]; len(p.told) != 1 || len(told) != 1 || len(told[0].Data.Drivers) != 1 {
		t.Fatalf("told %+v", p.told)
	}
	if got := p.told[company][0].Data.Drivers[0]; got.DriverID != abebe.UserID || got.Name != abebe.Name || got.Lat != 9.02 || got.Lng != 39 ||
		!got.At.Equal(newest.RecordedAt) || *got.SpeedKPH != 61.5 || *got.Battery != 80 {
		t.Errorf("told of %+v", got)
	}
}

// Nobody moved: nothing is written of where they are.
func TestStoreOldFixes(t *testing.T) {
	p := nothing()
	p.finds["LockDriverPositions"] = []any{store.LockDriverPositionsRow{DriverID: abebe.UserID, RecordedAt: now, StandingSince: now}}
	errs := p.positions(p.live(), nil).Store(t.Context(), []tracking.Batch{{TenantID: company, DriverID: abebe.UserID, Fixes: []tracking.Fix{fix(5, 9)}}, {}})
	if !slices.Equal(errs, []error{nil, nil}) || len(p.gave["CreateTrackingEvents"]) != 1 || len(p.gave["SetDriverPositions"]) != 0 {
		t.Errorf("%v, asked %v", errs, p.gave)
	}
}

// A batch that Postgres refuses fails alone.
func TestStoreWithOneRefused(t *testing.T) {
	gone := uuid.New()
	var batches []tracking.Batch
	for i := range 7 {
		f := fix(1, 9)
		if i == 4 {
			f.ShipmentID = gone
		}
		batches = append(batches, tracking.Batch{TenantID: company, DriverID: uuid.New(), Fixes: []tracking.Fix{f}})
	}
	p := nothing()
	p.refuses = func(name string, args []any) error {
		if name == "CreateTrackingEvents" && slices.Contains(args[2].([]uuid.UUID), gone) {
			return &pgconn.PgError{Code: "23503"}
		}
		return nil
	}
	for i, err := range p.positions(p.live(), nil).Store(t.Context(), batches) {
		if (err != nil) != (i == 4) {
			t.Errorf("batch %d: %v", i, err)
		}
	}
	if p.commits != 3 { // 0–2, 5–6 and 3 of them
		t.Errorf("%d transactions, want 3", p.commits)
	}
}

// When the database is what fails, all of them do, at once.
func TestStoreWithoutTheDatabase(t *testing.T) {
	batches := []tracking.Batch{
		{TenantID: company, DriverID: abebe.UserID, Fixes: []tracking.Fix{fix(1, 9)}},
		{TenantID: company, DriverID: uuid.New(), Fixes: []tracking.Fix{fix(1, 9)}},
	}
	for _, name := range []string{"CreateTrackingEvents", "LockDriverPositions", "SetDriverPositions", "Commit"} {
		p := nothing()
		p.fails[name] = errDown
		p.finds["SetDriverPositions"] = []any{struct{ ID uuid.UUID }{abebe.UserID}}
		l := p.live()
		for i, err := range p.positions(l, nil).Store(t.Context(), batches) {
			if !errors.Is(err, errDown) {
				t.Errorf("%s fails: batch %d: %v", name, i, err)
			}
		}
		if len(p.gave["CreateTrackingEvents"]) != 1 {
			t.Errorf("%s fails: tried %d times", name, len(p.gave["CreateTrackingEvents"]))
		}
		if l.Publish(t.Context()); len(p.told) != 0 {
			t.Errorf("%s fails, and the dashboards are told %v", name, p.told)
		}
	}
}

// At most 5,000 fixes go in a statement, and about as many in a transaction, however a
// day without signal comes.
func TestStoreALotOfThem(t *testing.T) {
	many := func(n int) tracking.Batch {
		return tracking.Batch{TenantID: company, DriverID: uuid.New(), Fixes: slices.Repeat([]tracking.Fix{fix(1, 9)}, n)}
	}
	p := nothing()
	p.positions(p.live(), nil).Store(t.Context(), []tracking.Batch{many(4999), many(1), many(1), many(10001), many(1)})
	var lengths []int
	for _, args := range p.gave["CreateTrackingEvents"] {
		lengths = append(lengths, len(args[10].([]uuid.UUID)))
	}
	if want := []int{5000, 1, 5000, 5000, 1, 1}; !slices.Equal(lengths, want) || p.commits != 4 {
		t.Errorf("statements of %v fixes in %d transactions, want %v in 4", lengths, p.commits, want)
	}

	// A statement that fails half-way through a batch fails the batch.
	p = nothing()
	p.fails["CreateTrackingEvents"] = errDown
	if errs := p.positions(p.live(), nil).Store(t.Context(), []tracking.Batch{many(5001)}); !errors.Is(errs[0], errDown) || len(p.gave["CreateTrackingEvents"]) != 1 {
		t.Errorf("%v, after %d statements", errs, len(p.gave["CreateTrackingEvents"]))
	}
}
