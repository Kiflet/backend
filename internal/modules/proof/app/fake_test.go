package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/storage"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
)

// played plays Postgres, with the rows that each query finds, the files' storage,
// and the modules that the use cases call. It has one load.
type played struct {
	pgx.Tx
	finds map[string][]any
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error
	gave  map[string][][]any // what each query was given, each time

	load shipments.Shipment
	// meanwhile is what happens before a transaction gets to hold the load.
	meanwhile func()
	// had says that the load was once the driver's who asks.
	had bool

	stored    map[string]string // the files, by their keys
	happened  []shipments.Change
	delivered []shipments.Delivery
	audited   []audit.Entry
	committed bool
	log       bytes.Buffer
}

// onTheWay is a load that its driver carries.
func onTheWay() (*played, identity.Actor) {
	driver := identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Abebe", Role: "driver"}
	return &played{
		finds: map[string][]any{
			"CreateProof":         {struct{ ID uuid.UUID }{uuid.New()}},
			"DeleteUnusedUploads": nil,
		},
		fails: map[string]error{}, gave: map[string][][]any{}, stored: map[string]string{},
		load: shipments.Shipment{
			ID: uuid.New(), TenantID: driver.TenantID, Status: shipments.StatusInTransit, DriverID: &driver.UserID,
			DestinationAddress: "Industrial zone", DestinationLat: new(8.54), DestinationLng: new(39.27), DestinationPrecise: true,
		},
	}, driver
}

func (p *played) proofs() *Proofs {
	return NewProofs(ProofsDeps{
		DB: p, Loads: p, Moves: p, Companies: companiesOf{p}, Uploads: p.uploads(), Files: p, Audit: p,
		Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(&p.log, nil)),
	})
}

func (p *played) uploads() *Uploads {
	return NewUploads(UploadsDeps{
		DB: p, Files: p, Secret: []byte("a secret"), Site: "https://kiflet.example/",
		Now: func() time.Time { return now },
	})
}

// asked notes that a query was run, and is the error it ends in.
func (p *played) asked(sql string, args []any) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.gave[name] = append(p.gave[name], args)
	return name, p.fails[name]
}

// Postgres.

func (p *played) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	if p.meanwhile != nil {
		p.meanwhile()
	}
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error {
	p.committed = p.fails["Commit"] == nil
	return p.fails["Commit"]
}
func (p *played) Rollback(context.Context) error { return nil }

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.asked(sql, args)
	return pgconn.CommandTag{}, err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.asked(sql, args)
	if err == nil && len(p.finds[name]) == 0 {
		err = pgx.ErrNoRows
	}
	return &rows{of: p.finds[name], at: 1, err: err}
}

func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	name, err := p.asked(sql, args)
	return &rows{of: p.finds[name]}, err
}

// rows are structs, whose fields are the columns.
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
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(of.Field(i))
	}
	return nil
}

// The storage.

func (p *played) Upload(_ context.Context, key string, content io.Reader, _ string) (string, error) {
	if err := p.fails["Upload "+nameIn(key)]; err != nil {
		return "", err
	}
	file, err := io.ReadAll(content)
	p.stored[key] = string(file)
	return key, err
}

// nameIn is a key without what is made up in it: photo_1 of pod/…/photo_1_….jpg.
func nameIn(key string) string {
	_, name, _ := strings.Cut(strings.TrimPrefix(key, "pod/"), "/")
	if parts := strings.Split(name, "_"); len(parts) > 3 {
		return strings.Join(parts[:len(parts)-3], "_")
	}
	return ""
}

func (p *played) Download(_ context.Context, key string) (io.ReadCloser, error) {
	file, ok := p.stored[key]
	if err := p.fails["Download"]; err != nil {
		return nil, err
	}
	if !ok {
		return nil, storage.ErrFileNotFound
	}
	return opened{strings.NewReader(file), p.fails["Close"]}, nil
}

type opened struct {
	io.Reader
	closes error
}

func (o opened) Close() error { return o.closes }

func (p *played) Delete(_ context.Context, key string) error {
	if _, ok := p.stored[key]; !ok {
		return storage.ErrFileNotFound
	}
	delete(p.stored, key)
	return p.fails["Delete"]
}

// The other modules.

func (p *played) Get(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	if tenantID != p.load.TenantID || id != p.load.ID {
		return shipments.Shipment{}, shipments.ErrNoShipment
	}
	return p.load, p.fails["Get"]
}

func (p *played) GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	sh, err := p.Get(ctx, conn, tenantID, id)
	return sh, errors.Join(err, p.fails["GetForUpdate"])
}

func (p *played) WasAssignedTo(_ context.Context, _ database.Conn, asked shipments.AssignedQuery) (bool, error) {
	return p.had && asked.TenantID == p.load.TenantID && asked.ShipmentID == p.load.ID, p.fails["WasAssignedTo"]
}

func (p *played) SetDriver(_ context.Context, _ database.Conn, to shipments.DriverChange) (shipments.Shipment, error) {
	p.load.DriverID = to.DriverID
	return p.load, p.fails["SetDriver"]
}

func (p *played) Record(
	_ context.Context, _ *database.Tx, _ identity.Actor, sh shipments.Shipment, happened shipments.Change,
) (bool, error) {
	if happened.Company.ID != sh.TenantID {
		return false, errors.New("whose load it is isn't said")
	}
	p.happened = append(p.happened, happened)
	return true, p.fails["Record "+happened.Type]
}

func (p *played) Deliver(
	_ context.Context, _ *database.Tx, _ identity.Actor, was shipments.Shipment, d shipments.Delivery,
) (shipments.Shipment, error) {
	if was.Status == shipments.StatusDelivered {
		return was, shipments.ErrSameStatus
	}
	p.delivered = append(p.delivered, d)
	was.Status = shipments.StatusDelivered
	return was, p.fails["Deliver"]
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.audited = append(p.audited, e)
}

// companiesOf plays the companies' settings, beside the loads, whose Get differs.
type companiesOf struct{ *played }

func (c companiesOf) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id}, c.fails["Company"]
}
