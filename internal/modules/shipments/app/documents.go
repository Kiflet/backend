package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/storage"
)

// onLoad is what the log of who did what calls a load.
const onLoad = "shipment"

// files are where the documents' files are kept (pkg/storage.Storage).
type files interface {
	Upload(ctx context.Context, key string, content io.Reader, contentType string) (string, error)
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// Papers are what the office keeps with a load: its documents, and what its
// customer is charged for it.
type Papers struct {
	db       db
	loads    Service
	standing standing
	files    files
	audit    auditLog
	log      *slog.Logger
}

// PapersDeps are what Papers needs of the rest of the app.
type PapersDeps struct {
	DB       db
	Loads    Service
	Standing standing
	Files    files
	Audit    auditLog
	Log      *slog.Logger
}

// NewPapers makes Papers.
func NewPapers(d PapersDeps) *Papers {
	return &Papers{db: d.DB, loads: d.Loads, standing: d.Standing, files: d.Files, audit: d.Audit, log: d.Log}
}

// Document is a file kept with a load.
type Document struct {
	ID          uuid.UUID
	Kind        string
	Name        string
	ContentType string
	SizeBytes   int
	AddedBy     string
	AddedAt     time.Time

	key string // where its file is
}

func documentOf(d store.ShipmentDocument) Document {
	return Document{
		ID: d.ID, Kind: d.Kind, Name: d.Name, ContentType: d.ContentType, SizeBytes: int(d.SizeBytes),
		AddedBy: d.UploadedByName, AddedAt: d.CreatedAt, key: d.StorageKey,
	}
}

var errNoDocument = apperror.NotFound("Document not found.")

// Documents are a load's documents, newest first.
func (p *Papers) Documents(ctx context.Context, tenantID, load uuid.UUID) ([]Document, error) {
	rows, err := store.New(p.db).ListShipmentDocuments(ctx, store.ListShipmentDocumentsParams{
		TenantID: tenantID, ShipmentID: load,
	})
	if err != nil {
		return nil, fmt.Errorf("list a load's documents: %w", err)
	}
	documents := make([]Document, len(rows))
	for i, d := range rows {
		documents[i] = documentOf(d)
	}
	return documents, nil
}

// Upload is a file to keep with a load.
type Upload struct {
	Load uuid.UUID
	Kind string
	// Name is the file's own; without one it is named by its kind.
	Name    string
	Content []byte
}

// AddDocument keeps a file with a load.
func (p *Papers) AddDocument(ctx context.Context, by identity.Actor, u Upload) (Document, error) {
	file, err := domain.CheckDocument(u.Kind, u.Name, u.Content)
	if err != nil {
		return Document{}, err
	}
	sh, err := p.loads.Get(ctx, p.db, by.TenantID, u.Load)
	if err != nil {
		return Document{}, err
	}
	if sh.AnonymisedAt != nil {
		return Document{}, apperror.Invalid("file",
			"This shipment's details were removed at the end of the keeping period, so it takes no new documents.")
	}
	// Before the file is stored, so that one too many costs no upload, and again
	// as it is recorded.
	if err := hasRoomForDocument(ctx, p.db, by.TenantID, u.Load); err != nil {
		return Document{}, err
	}
	key := fmt.Sprintf("documents/%s/%s/%s%s", by.TenantID, u.Load, rand.Text(), file.Ext)
	if _, err := p.files.Upload(ctx, key, bytes.NewReader(u.Content), file.ContentType); err != nil {
		return Document{}, fmt.Errorf("store a document: %w", err)
	}
	added, err := p.recordDocument(ctx, by, u, file, key)
	if err != nil {
		p.forget(ctx, key)
		return Document{}, err
	}
	return added, nil
}

// recordDocument records a document whose file is stored under key.
func (p *Papers) recordDocument(
	ctx context.Context, by identity.Actor, u Upload, file domain.File, key string,
) (added Document, err error) {
	err = p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := p.standing.RequireWritable(ctx, tx, by.TenantID); err != nil {
			return err
		}
		if err := hasRoomForDocument(ctx, tx, by.TenantID, u.Load); err != nil {
			return err
		}
		row, err := store.New(tx).CreateShipmentDocument(ctx, store.CreateShipmentDocumentParams{
			TenantID: by.TenantID, ShipmentID: u.Load, Kind: file.Kind, Name: file.Name, StorageKey: key,
			ContentType: file.ContentType, SizeBytes: int32(len(u.Content)), // at most domain.MaxDocumentBytes
			UploadedBy: database.OrNull(by.UserID), UploadedByName: by.Name,
		})
		if err != nil {
			return fmt.Errorf("record a document: %w", err)
		}
		added = documentOf(row)
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "document_added", EntityType: onLoad, EntityID: u.Load,
			NewValue: map[string]any{"document": file.Name, "kind": file.Kind, "bytes": len(u.Content)},
		}.By(by))
		return nil
	})
	return added, err
}

func hasRoomForDocument(ctx context.Context, conn database.Conn, tenantID, load uuid.UUID) error {
	n, err := store.New(conn).CountShipmentDocuments(ctx, store.CountShipmentDocumentsParams{
		TenantID: tenantID, ShipmentID: load,
	})
	if err != nil {
		return fmt.Errorf("count a load's documents: %w", err)
	}
	if n >= domain.MaxDocumentsPerLoad {
		return domain.ErrTooManyDocuments
	}
	return nil
}

// OpenDocument is one of a load's documents, and its file, for the caller to
// close.
func (p *Papers) OpenDocument(ctx context.Context, tenantID, load, id uuid.UUID) (Document, io.ReadCloser, error) {
	row, err := store.New(p.db).GetShipmentDocument(ctx, store.GetShipmentDocumentParams{
		TenantID: tenantID, ShipmentID: load, ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, nil, errNoDocument
	}
	if err != nil {
		return Document{}, nil, fmt.Errorf("find a document: %w", err)
	}
	file, err := p.files.Download(ctx, row.StorageKey)
	if errors.Is(err, storage.ErrFileNotFound) {
		return Document{}, nil, apperror.NotFound("File not found.")
	}
	if err != nil {
		return Document{}, nil, fmt.Errorf("open a document: %w", err)
	}
	return documentOf(row), file, nil
}

// RemoveDocument deletes a document and its file.
func (p *Papers) RemoveDocument(ctx context.Context, by identity.Actor, load, id uuid.UUID) error {
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		key, err := store.New(tx).DeleteShipmentDocument(ctx, store.DeleteShipmentDocumentParams{
			TenantID: by.TenantID, ShipmentID: load, ID: id,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoDocument
		}
		if err != nil {
			return fmt.Errorf("remove a document: %w", err)
		}
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "document_removed", EntityType: onLoad, EntityID: load,
			OldValue: map[string]any{"document": id},
		}.By(by))
		tx.AfterCommit(func() { p.forget(ctx, key) })
		return nil
	})
}

// forget deletes a file that no document has. One left behind takes room and
// harms nothing, so what was done stands without it.
func (p *Papers) forget(ctx context.Context, key string) {
	if err := p.files.Delete(context.WithoutCancel(ctx), key); err != nil {
		p.log.WarnContext(ctx, "a document's file could not be deleted", logger.Err(err), slog.String("key", key))
	}
}
