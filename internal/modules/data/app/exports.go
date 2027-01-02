package app

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// readDB is database.Pool, as a download reads it.
type readDB interface {
	database.Conn
	FromCopy(ctx context.Context, read func(ctx context.Context) error) error
	Snapshot(ctx context.Context, read func(ctx context.Context, conn database.Conn) error) error
}

// companyNames are the companies (tenancy/app.Companies).
type companyNames interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// Exports are the downloads of everything that a company holds (AC-041.5).
type Exports struct{ ExportsDeps }

// ExportsDeps are what Exports need.
type ExportsDeps struct {
	DB        readDB
	Companies companyNames
	Files     files
	Audit     auditLog
	Now       func() time.Time
}

// NewExports makes Exports.
func NewExports(d ExportsDeps) *Exports { return &Exports{d} }

// Export is everything that a company holds, but for its files.
type Export struct {
	Company string
	At      time.Time

	Shipments  []store.ExportShipmentsRow
	Events     []store.ExportEventsRow
	Deliveries []store.ExportDeliveriesRow
	People     []store.ExportPeopleRow
	Vehicles   []store.ExportVehiclesRow
	Documents  []store.ExportDocumentsRow
	Charges    []store.ExportChargesRow
}

// Export reads what the company of an administrator holds, from the copy of the database when
// there is one, and records that they took it.
func (e *Exports) Export(ctx context.Context, by identity.Actor) (Export, error) {
	if !by.CanManageCompany() || by.IsPlatformAdmin() {
		return Export{}, identity.ErrNotAllowed
	}
	var out Export
	err := e.DB.FromCopy(ctx, func(ctx context.Context) error {
		// One moment for all of it, so that the files agree with each other.
		return e.DB.Snapshot(ctx, func(ctx context.Context, conn database.Conn) (err error) {
			out, err = e.read(ctx, conn, by.TenantID)
			return err
		})
	})
	if err != nil {
		return Export{}, fmt.Errorf("read all that a company holds: %w", err)
	}
	e.Audit.Write(ctx, e.DB, audit.Entry{
		Action: "data_exported", EntityType: audit.OnCompany, EntityID: by.TenantID,
		NewValue: map[string]int{
			"shipments": len(out.Shipments), "deliveries": len(out.Deliveries), "people": len(out.People),
		},
	}.By(by))
	return out, nil
}

func (e *Exports) read(ctx context.Context, conn database.Conn, company uuid.UUID) (Export, error) {
	c, err := e.Companies.Get(ctx, conn, company)
	if err != nil {
		return Export{}, err
	}
	out, q := Export{Company: c.Name, At: e.Now()}, store.New(conn)
	if out.Shipments, err = q.ExportShipments(ctx, company); err != nil {
		return Export{}, err
	}
	if out.Events, err = q.ExportEvents(ctx, company); err != nil {
		return Export{}, err
	}
	if out.Deliveries, err = q.ExportDeliveries(ctx, company); err != nil {
		return Export{}, err
	}
	if out.People, err = q.ExportPeople(ctx, company); err != nil {
		return Export{}, err
	}
	if out.Vehicles, err = q.ExportVehicles(ctx, company); err != nil {
		return Export{}, err
	}
	if out.Documents, err = q.ExportDocuments(ctx, company); err != nil {
		return Export{}, err
	}
	out.Charges, err = q.ExportCharges(ctx, company)
	return out, err
}

// Open is one of the files that an Export names. Whoever opens it closes it.
func (e *Exports) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	file, err := e.Files.Download(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("open a stored file: %w", err)
	}
	return file, nil
}
