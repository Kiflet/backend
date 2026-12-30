// Package app is the proof module's use cases, on Postgres and the files' storage.
// Proofs are the deliveries that drivers record and the office reviews, and Uploads
// the pictures that an app sends before the delivery that names them.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/storage"
)

// db is database.Pool, as the use cases use it.
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// loads are the companies' loads (shipments/app.Service).
type loads interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)
	GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)
	WasAssignedTo(ctx context.Context, conn database.Conn, asked shipments.AssignedQuery) (bool, error)
	SetDriver(ctx context.Context, conn database.Conn, to shipments.DriverChange) (shipments.Shipment, error)
	Record(
		ctx context.Context, tx *database.Tx, by identity.Actor, sh shipments.Shipment, happened shipments.Change,
	) (bool, error)
}

// moves complete a load (shipments/app.Moves).
type moves interface {
	Deliver(
		ctx context.Context, tx *database.Tx, by identity.Actor, was shipments.Shipment, d shipments.Delivery,
	) (shipments.Shipment, error)
}

// companies are the companies' settings (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// auditLog is the log of who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// Proofs are the deliveries that drivers record.
type Proofs struct {
	db        db
	loads     loads
	moves     moves
	companies companies
	uploads   *Uploads
	files     files
	audit     auditLog
	now       func() time.Time
	log       *slog.Logger
}

// ProofsDeps are what Proofs needs of the rest of the app.
type ProofsDeps struct {
	DB        db
	Loads     loads
	Moves     moves
	Companies companies
	Uploads   *Uploads
	Files     files
	Audit     auditLog
	Now       func() time.Time
	Log       *slog.Logger
}

// NewProofs makes Proofs.
func NewProofs(d ProofsDeps) *Proofs {
	return &Proofs{
		db: d.DB, loads: d.Loads, moves: d.Moves, companies: d.Companies, uploads: d.Uploads,
		files: d.Files, audit: d.Audit, now: d.Now, log: d.Log,
	}
}

// Deliveries are the proofs of a load's delivery: the accepted one first, then
// those held for review or dismissed, the newest first.
func (p *Proofs) Deliveries(ctx context.Context, tenantID, load uuid.UUID) ([]proof.Delivery, error) {
	rows, err := store.New(p.db).ListProofs(ctx, store.ListProofsParams{TenantID: tenantID, ShipmentID: load})
	if err != nil {
		return nil, fmt.Errorf("list the proofs of a load's delivery: %w", err)
	}
	deliveries := make([]proof.Delivery, len(rows))
	for i, row := range rows {
		deliveries[i] = deliveryOf(row)
	}
	return deliveries, nil
}

func deliveryOf(row store.ListProofsRow) proof.Delivery {
	d := proof.Delivery{
		ID: row.ID, State: row.Status, Driver: row.DriverName,
		ReceivedBy: row.RecipientName, ReceivedByPhone: row.RecipientPhone, Notes: database.OrZero(row.DeliveryNotes),
		RecordedAt: row.RecordedAt, Signed: row.HasSignature, Photos: make([]int, len(row.Photos)),
		At: domain.PlaceOf(&row.Latitude, &row.Longitude), Verified: row.LocationVerified,
		DistanceM: row.LocationMismatchMeters, AwayBecause: row.LocationReason,
		HeldBecause: database.OrZero(row.HeldReason), ReviewedAt: row.ReviewedAt, ReviewedBy: row.ReviewerName,
	}
	for i, n := range row.Photos {
		d.Photos[i] = int(n)
	}
	if row.Status == domain.Accepted {
		d.SyncedAt = row.SyncedAt
	}
	return d
}

// Accepted is the proof that completed a load; nil for a load without one.
func (p *Proofs) Accepted(ctx context.Context, tenantID, load uuid.UUID) (*proof.Delivery, error) {
	deliveries, err := p.Deliveries(ctx, tenantID, load)
	if err != nil || len(deliveries) == 0 || deliveries[0].State != domain.Accepted {
		return nil, err
	}
	return &deliveries[0], nil
}

// CountHeld is how many proofs of a load's delivery wait for the office, read
// through conn.
func (p *Proofs) CountHeld(ctx context.Context, conn database.Conn, tenantID, load uuid.UUID) (int, error) {
	n, err := store.New(conn).CountHeldProofs(ctx, store.CountHeldProofsParams{TenantID: tenantID, ShipmentID: load})
	if err != nil {
		return 0, fmt.Errorf("count the proofs held for review: %w", err)
	}
	return int(n), nil
}

// Recipients are the people who signed for the deliveries to each of these phones in
// the last year, the latest first, no more than most of each (FR-020 AC-020.4). They
// are read through conn.
func (p *Proofs) Recipients(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, phones []string, most int,
) (map[string][]string, error) {
	rows, err := store.New(conn).ListRecentRecipients(ctx, store.ListRecentRecipientsParams{
		TenantID: tenantID, Phones: phones,
	})
	if err != nil {
		return nil, fmt.Errorf("list who signed for deliveries before: %w", err)
	}
	signed := map[string][]string{}
	for _, row := range rows {
		if len(signed[row.ReceiverPhone]) < most {
			signed[row.ReceiverPhone] = append(signed[row.ReceiverPhone], row.RecipientName)
		}
	}
	return signed, nil
}

var (
	errNoPicture = apperror.NotFound("File not found.")
	errLost      = apperror.NotFound("Not found.")
)

// Picture opens a picture of one of a load's proofs: 0 is the signature, then the
// photos.
func (p *Proofs) Picture(ctx context.Context, tenantID, load, id uuid.UUID, n int) (proof.Picture, error) {
	if n < 0 || n > domain.MaxPhotos {
		return proof.Picture{}, errNoPicture
	}
	row, err := store.New(p.db).GetPicture(ctx, store.GetPictureParams{
		TenantID: tenantID, ShipmentID: load, PodID: id, Position: int16(n),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return proof.Picture{}, errNoPicture
	}
	if err != nil {
		return proof.Picture{}, fmt.Errorf("find a picture of a delivery: %w", err)
	}
	content, err := p.files.Download(ctx, row.StorageKey)
	if errors.Is(err, storage.ErrFileNotFound) {
		return proof.Picture{}, errLost
	}
	if err != nil {
		return proof.Picture{}, fmt.Errorf("open a picture of a delivery: %w", err)
	}
	return proof.Picture{ContentType: typeOf(row), Content: content}, nil
}
