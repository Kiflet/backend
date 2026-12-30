package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")

	company, truck = uuid.UUID{9}, uuid.UUID{8}
	abebe          = identity.Actor{TenantID: company, UserID: uuid.UUID{2}, Name: "Abebe", Role: "driver", Source: "app"}
)

// played plays Postgres, with the rows that each query finds, and the modules that the
// sync calls.
type played struct {
	pgx.Tx
	finds map[string][]any
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	gave  map[string][][]any // what each query was given, each time
	ran   []string           // what was asked, in order

	loads   []shipments.Shipment
	notes   []shipments.DriverMessage
	toAll   []messaging.Message
	person  identity.User
	carried []uuid.UUID

	did    []string // what the driver is said to have done, in order
	moved  []shipments.StatusChange
	proved []proof.Recorded
	trail  tracking.Sent
	chosen []fleet.AppSettings
	log    bytes.Buffer
}

func onDuty() *played {
	return &played{
		finds: map[string][]any{}, fails: map[string]error{}, gave: map[string][][]any{},
		person: identity.User{
			ID: abebe.UserID, TenantID: company, FullName: "Abebe Kebede", Phone: new("0911000001"), VehicleID: &truck,
			Language: new("am"), AppVibrate: true,
		},
	}
}

func (p *played) clock() time.Time { return now }

func (p *played) sync() *Sync {
	return NewSync(SyncDeps{
		DB: p, Phones: NewPhones(p, p.clock), Moves: p, Notes: p, Proofs: p, Positions: p, Loads: p, Fleet: p,
		People: peopleOf{p}, Companies: companiesOf{p}, Broadcasts: p, Alerts: p, SMSNumber: "8181", Now: p.clock,
		Log: slog.New(slog.NewTextHandler(&p.log, nil)),
	})
}

// asked notes that something was asked for, and is the error it ends in.
func (p *played) asked(name string, args ...any) error {
	p.ran = append(p.ran, name)
	p.gave[name] = append(p.gave[name], args)
	return p.fails[name]
}

// Postgres.

func (p *played) Snapshot(ctx context.Context, read func(context.Context, database.Conn) error) error {
	if err := read(ctx, p); err != nil {
		return err
	}
	return p.fails["Commit"]
}
func (p *played) Commit(context.Context) error   { return p.fails["Commit"] }
func (p *played) Rollback(context.Context) error { return nil }

func nameOf(sql string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	return name
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("DELETE 3"), p.asked(nameOf(sql), args...)
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name := nameOf(sql)
	err := p.asked(name, args...)
	if err == nil && len(p.finds[name]) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: p.finds[name], at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	return &rows{of: p.finds[nameOf(sql)]}, p.asked(nameOf(sql), args...)
}

// rows are structs, whose fields are the columns, or a column alone.
type rows struct {
	pgx.Rows
	of  []any
	at  int
	err error
}

func (r *rows) Next() bool { r.at++; return r.at <= len(r.of) }
func (r *rows) Close()     {}
func (r *rows) Err() error { return r.err }
func (r *rows) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	of := reflect.ValueOf(r.of[r.at-1])
	if len(to) == 1 {
		reflect.ValueOf(to[0]).Elem().Set(of)
		return nil
	}
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(of.Field(i))
	}
	return nil
}

// The other modules.

func (p *played) Change(
	_ context.Context, by identity.Actor, id uuid.UUID, _ versions.Expected, asked shipments.StatusChange,
) (shipments.Shipment, error) {
	p.did, p.moved = append(p.did, asked.Status), append(p.moved, asked)
	return shipments.Shipment{}, p.asked("Change", by, id)
}

func (p *played) WriteToOffice(
	_ context.Context, by identity.Actor, id uuid.UUID, message, clientID string, at time.Time,
) error {
	p.did = append(p.did, message)
	return p.asked("WriteToOffice", by, id, message, clientID, at)
}

func (p *played) Record(_ context.Context, by identity.Actor, said proof.Recorded) error {
	p.did, p.proved = append(p.did, "delivered to "+said.ReceivedBy), append(p.proved, said)
	return p.asked("Record", by)
}

func (p *played) Recipients(
	_ context.Context, _ database.Conn, tenantID uuid.UUID, phones []string, most int,
) (map[string][]string, error) {
	return map[string][]string{"0922000001": {"Sara", "Hana"}}, p.asked("Recipients", tenantID, phones, most)
}

func (p *played) Take(_ context.Context, by identity.Actor, sent tracking.Sent) int {
	p.trail = sent
	_ = p.asked("Take", by) //nolint:errcheck // it answers with no error
	return len(sent.Fixes)
}

func (p *played) HeldAmong(_ context.Context, _ database.Conn, q shipments.HeldQuery) ([]uuid.UUID, error) {
	return p.carried, p.asked("HeldAmong", q)
}

func (p *played) ByIDs(
	_ context.Context, _ database.Conn, tenantID uuid.UUID, ids []uuid.UUID,
) ([]shipments.Shipment, error) {
	var found []shipments.Shipment
	for _, l := range p.loads {
		if slices.Contains(ids, l.ID) {
			found = append(found, l)
		}
	}
	return found, p.asked("ByIDs", tenantID, ids)
}

func (p *played) ForDriverSync(
	_ context.Context, _ database.Conn, q shipments.SyncQuery,
) ([]shipments.Shipment, error) {
	return p.loads, p.asked("ForDriverSync", q)
}

func (p *played) UnassignedFromDriverSince(
	_ context.Context, _ database.Conn, q shipments.UnassignedQuery,
) ([]uuid.UUID, error) {
	return []uuid.UUID{{77}}, p.asked("UnassignedFromDriverSince", q)
}

func (p *played) DriverMessages(
	_ context.Context, _ database.Conn, q shipments.DriverMessagesQuery,
) ([]shipments.DriverMessage, error) {
	return p.notes, p.asked("DriverMessages", q)
}

func (p *played) ForDriver(_ context.Context, _ database.Conn, q messaging.DriverQuery) ([]messaging.Message, error) {
	return p.toAll, p.asked("ForDriver", q)
}

func (p *played) Vehicle(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error) {
	v, err := fleet.Vehicle{}, p.asked("Vehicle", tenantID, id)
	if err == nil {
		v.Plate = "3-A12345"
	}
	return v, err
}

func (p *played) Plates(
	_ context.Context, _ database.Conn, tenantID uuid.UUID, ids []uuid.UUID,
) (map[uuid.UUID]string, error) {
	return map[uuid.UUID]string{truck: "3-A12345"}, p.asked("Plates", tenantID, ids)
}

func (p *played) SetDriverAppSettings(
	_ context.Context, _ database.Conn, tenantID, driverID uuid.UUID, s fleet.AppSettings,
) error {
	p.chosen = append(p.chosen, s)
	return p.asked("SetDriverAppSettings", tenantID, driverID)
}

func (p *played) DriverBack(_ context.Context, driverID uuid.UUID) error {
	return p.asked("DriverBack", driverID)
}

type peopleOf struct{ *played }

func (p peopleOf) Get(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	return p.person, p.asked("Person", tenantID, id)
}

type companiesOf struct{ *played }

func (p companiesOf) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	c := tenancy.Company{ID: id}
	c.Name, c.ContactPhone = "Abyssinia", "0115000000"
	return c, p.asked("Company", id)
}

// feedOf has the driver's feed say these entries, up to a number.
func (p *played) feedOf(last int64, entries ...store.ListFeedEntriesRow) {
	p.finds["GetFeedHead"] = []any{store.GetFeedHeadRow{Seq: last}}
	for _, e := range entries {
		p.finds["ListFeedEntries"] = append(p.finds["ListFeedEntries"], e)
	}
}
