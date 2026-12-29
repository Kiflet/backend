package app

import (
	"context"
	"errors"
	"iter"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// shelf is Postgres, with the rows that each query finds, and the fleet module.
type shelf struct {
	finds  map[string][]any
	fails  map[string]error
	gave   map[string][][]any // what each query was given, each time
	copied int                // how many times the copy was read
}

func (s *shelf) asked(name string, args []any) error {
	if s.gave == nil {
		s.gave = map[string][][]any{}
	}
	s.gave[name] = append(s.gave[name], args)
	return s.fails[name]
}

func (s *shelf) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	name := queryName(sql)
	if len(s.finds[name]) == 0 {
		return pgconn.NewCommandTag("DELETE 0"), s.asked(name, args)
	}
	return pgconn.NewCommandTag("DELETE 1"), s.asked(name, args)
}

func (s *shelf) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name := queryName(sql)
	if err := s.asked(name, args); err != nil {
		return row{err: err}
	}
	return row{of: s.finds[name][0]}
}

// Query finds the rows that are left from the offset on, for ListShipments.
func (s *shelf) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name := queryName(sql)
	found := s.finds[name]
	if name == "ListShipments" {
		offset, limit := int(args[len(args)-2].(int32)), int(args[len(args)-1].(int32))
		found = found[min(offset, len(found)):min(offset+limit, len(found))]
	}
	return &records{of: found}, s.asked(name, args)
}

func (s *shelf) FromCopy(ctx context.Context, read func(context.Context) error) error {
	s.copied++
	return read(ctx)
}

func (s *shelf) Names(_ context.Context, _ database.Conn, tenantID uuid.UUID) (fleet.Names, error) {
	return fleet.Names{Drivers: []fleet.DriverName{{ID: tenantID}}}, s.fails["Names"]
}

func (s *shelf) board() *Board {
	return NewBoard(BoardDeps{DB: s, Loads: New(events.Bus(nil)), Fleet: s})
}

// records are rows: structs, whose fields are the columns, and those of a load
// within them.
type records struct {
	pgx.Rows
	of []any
	at int
}

func (r *records) Next() bool { r.at++; return r.at <= len(r.of) }
func (r *records) Close()     {}
func (r *records) Err() error { return nil }
func (r *records) Scan(to ...any) error {
	var columns []reflect.Value
	for _, v := range reflect.ValueOf(r.of[r.at-1]).Fields() {
		if load, ok := v.Interface().(store.Shipment); ok {
			for _, column := range reflect.ValueOf(load).Fields() {
				columns = append(columns, column)
			}
			continue
		}
		columns = append(columns, v)
	}
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(columns[i])
	}
	return nil
}

var errDown = errors.New("the database is down")

func TestListOfLoads(t *testing.T) {
	company, synced := uuid.New(), now
	s := &shelf{finds: map[string][]any{
		"ListShipments": {
			store.ListShipmentsRow{Shipment: store.Shipment{TrackingNumber: "ET-1"}, DriverName: new("Abebe"), VehiclePlate: new("3-A1 AA"), DriverLastSync: &synced},
			store.ListShipmentsRow{Shipment: store.Shipment{TrackingNumber: "ET-2"}},
			store.ListShipmentsRow{Shipment: store.Shipment{TrackingNumber: "ET-3"}},
		},
		"CountShipments":         {struct{ N int64 }{3}},
		"CountShipmentsByStatus": {store.CountShipmentsByStatusRow{Status: "pending", Total: 2}, store.CountShipmentsByStatusRow{Status: "issue", Total: 1}},
	}}
	found, total, err := s.board().List(t.Context(), company, Filter{Priority: "urgent"}, 1, 2)
	if err != nil || total != 3 || len(found) != 2 {
		t.Fatalf("found %+v of %d, %v", found, total, err)
	}
	if l := found[0]; l.TrackingNumber != "ET-1" || l.Driver != "Abebe" || l.Plate != "3-A1 AA" || !l.DriverSyncedAt.Equal(synced) {
		t.Errorf("the first: %+v", l)
	}
	if l := found[1]; l.Driver != "" || l.Plate != "" || l.DriverSyncedAt != nil {
		t.Errorf("one without a driver: %+v", l)
	}
	if second, _, err := s.board().List(t.Context(), company, Filter{}, 2, 2); err != nil || len(second) != 1 || second[0].TrackingNumber != "ET-3" {
		t.Errorf("the second page: %+v, %v", second, err)
	}
	// It counts what it lists.
	if listed, counted := s.gave["ListShipments"][0], s.gave["CountShipments"][0]; !reflect.DeepEqual(listed[:10], counted) || listed[0] != company {
		t.Errorf("listed with %v, counted with %v", listed, counted)
	}
	counts, err := s.board().Counts(t.Context(), company)
	if err != nil || counts["pending"] != 2 || counts["issue"] != 1 {
		t.Errorf("counted %v, %v", counts, err)
	}
	if names, err := s.board().Names(t.Context(), company); err != nil || names.Drivers[0].ID != company {
		t.Errorf("names: %+v, %v", names, err)
	}

	for _, query := range []string{"ListShipments", "CountShipments"} {
		s.fails = map[string]error{query: errDown}
		if _, _, err := s.board().List(t.Context(), company, Filter{}, 1, 2); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", query, err)
		}
	}
	s.fails = map[string]error{"CountShipmentsByStatus": errDown}
	if _, err := s.board().Counts(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("without the counts: %v", err)
	}
}

func TestFilter(t *testing.T) {
	company, driver, truck := uuid.New(), uuid.New(), uuid.New()
	from, until := now, now.Add(time.Hour)
	got := Filter{
		Statuses: []string{"pending"}, DriverID: driver, VehicleID: truck, Priority: "high", From: &from, Until: &until,
		Origin: " Adama ", Destination: " Mojo ", Search: ` 50%_\ `, Sort: "eta_asc",
	}.params(company)
	want := store.ListShipmentsParams{
		TenantID: company, Statuses: []string{"pending"}, DriverID: &driver, VehicleID: &truck, Priority: new("high"),
		DateFrom: &from, DateTo: &until, Origin: new("Adama"), Destination: new("Mojo"), Query: new(`50\%\_\\`), Sort: "eta_asc",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("asked %+v, want %+v", got, want)
	}
	// What isn't given, or can't be, narrows nothing; no statuses are an empty
	// list, since the query counts them.
	nothing := store.ListShipmentsParams{TenantID: company, Statuses: []string{}, Sort: domain.NewestFirst}
	for _, f := range []Filter{{}, {Priority: "wrong", Sort: "wrong", Origin: " ", Destination: " ", Search: " "}} {
		if got := f.params(company); !reflect.DeepEqual(got, nothing) {
			t.Errorf("%+v asked %+v, want %+v", f, got, nothing)
		}
	}
	for typed, kept := range map[string]string{"+251911223344": "0911223344", "0911 22 33 44": "0911223344", "0911": "0911"} {
		if got := (Filter{Search: typed}).params(company).Query; got == nil || *got != kept {
			t.Errorf("searched for %q as %v, want %q", typed, got, kept)
		}
	}
}

func TestEveryLoad(t *testing.T) {
	company := uuid.New()
	s := &shelf{finds: map[string][]any{"ListShipments": slices.Repeat([]any{store.ListShipmentsRow{}}, 2*filePage)}}
	n := 0
	for _, err := range s.board().Every(t.Context(), company, Filter{}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2*filePage || s.copied != 3 || len(s.gave["ListShipments"]) != 3 {
		t.Errorf("read %d loads in %d parts, of the copy %d", n, len(s.gave["ListShipments"]), s.copied)
	}
	next, stop := iter.Pull2(s.board().Every(t.Context(), company, Filter{}))
	_, err, _ := next()
	stop()
	if err != nil || s.copied != 4 {
		t.Errorf("read on, to %d parts, once no one wanted more: %v", s.copied, err)
	}
	s.fails = map[string]error{"ListShipments": errDown}
	var failed []error
	for _, err := range s.board().Every(t.Context(), company, Filter{}) {
		failed = append(failed, err)
	}
	if len(failed) != 1 || !errors.Is(failed[0], errDown) {
		t.Errorf("without the database: %v", failed)
	}
}

func TestViews(t *testing.T) {
	by := identity.Actor{TenantID: uuid.New(), UserID: uuid.New()}
	kept := store.SavedFilter{ID: uuid.New(), Name: "Late", Query: "tab=attention"}
	s := &shelf{finds: map[string][]any{"ListSavedFilters": {kept}, "SaveFilter": {kept}, "DeleteSavedFilter": {kept}}}
	views := NewViews(s)
	want := View{ID: kept.ID, Name: "Late", Query: "tab=attention"}
	if got, err := views.List(t.Context(), by); err != nil || !slices.Equal(got, []View{want}) {
		t.Errorf("listed %+v, %v", got, err)
	}
	if got, err := views.Save(t.Context(), by, " Late  to Mojo ", "tab=attention"); err != nil || got != want {
		t.Errorf("saved %+v, %v", got, err)
	}
	if got := s.gave["SaveFilter"][0]; !reflect.DeepEqual(got, []any{by.TenantID, by.UserID, "Late to Mojo", "tab=attention"}) {
		t.Errorf("stored %v", got)
	}
	if err := views.Remove(t.Context(), by, kept.ID); err != nil {
		t.Errorf("removed: %v", err)
	}
	if got := s.gave["DeleteSavedFilter"][0]; !reflect.DeepEqual(got, []any{kept.ID, by.TenantID, by.UserID}) {
		t.Errorf("removed with %v", got)
	}
	s.finds["DeleteSavedFilter"] = nil
	if err := refusal(t, views.Remove(t.Context(), by, kept.ID)); err == nil || err.Message != "That view was already removed." {
		t.Errorf("removed twice: %v", err)
	}
}

func TestViewsRefused(t *testing.T) {
	by := identity.Actor{TenantID: uuid.New(), UserID: uuid.New()}
	full := make([]any, maxViews)
	for i := range full {
		full[i] = store.SavedFilter{Name: "View " + string(rune('A'+i))}
	}
	s := &shelf{finds: map[string][]any{"ListSavedFilters": full, "SaveFilter": {store.SavedFilter{}}}}
	for name, c := range map[string]struct{ name, query, want string }{
		"no name":       {" ", "tab=active", "Name the view, for example “Late to Djibouti”."},
		"a long name":   {strings.Repeat("ሀ", 41), "tab=active", "Keep the name under 40 characters."},
		"no filter":     {"All", "", "Choose a filter or a tab first: this view shows every shipment."},
		"a long filter": {"Long", strings.Repeat("a", 1001), "That filter is too long to save."},
		"one too many":  {"View Z", "tab=active", "You have 20 saved views, the most there can be. Remove one first."},
	} {
		_, err := NewViews(s).Save(t.Context(), by, c.name, c.query)
		if e := refusal(t, err); e == nil || e.Message != c.want || e.Field != "name" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(s.gave["SaveFilter"]) != 0 {
		t.Error("saved what was refused")
	}
	for _, name := range []string{"View A", strings.Repeat("ሀ", 40)} { // in place of one, and as long as can be
		if name != "View A" {
			s.finds["ListSavedFilters"] = full[1:]
		}
		if _, err := NewViews(s).Save(t.Context(), by, name, strings.Repeat("a", 1000)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, query := range []string{"ListSavedFilters", "SaveFilter", "DeleteSavedFilter"} {
		s.fails = map[string]error{query: errDown}
		_, saved := NewViews(s).Save(t.Context(), by, "View A", "tab=active")
		if err := errors.Join(saved, NewViews(s).Remove(t.Context(), by, uuid.New())); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", query, err)
		}
	}
}
