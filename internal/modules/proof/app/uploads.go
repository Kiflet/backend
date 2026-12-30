package app

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // a file's digest, as S3's Content-MD5, not a secret
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/storage"
)

const (
	// linkFor is how long an upload's URL works.
	linkFor = 15 * time.Minute
	// uploadsKeptFor is how long an upload that no delivery used is kept: long
	// enough for a driver offline for days to send the delivery that names it.
	uploadsKeptFor = 30 * 24 * time.Hour
)

// files are where the pictures are kept (pkg/storage.Storage). One that is a
// storage.Presigner takes the apps' uploads itself.
type files interface {
	Upload(ctx context.Context, key string, content io.Reader, contentType string) (string, error)
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// Uploads are the files that drivers' apps are about to put in storage, before the
// deliveries that use them are sent.
type Uploads struct {
	db    database.Conn
	files files
	links links
	now   func() time.Time
}

// UploadsDeps are what Uploads needs of the rest of the app.
type UploadsDeps struct {
	DB    database.Conn
	Files files
	// Secret signs the API's own upload URLs, which are under Site.
	Secret []byte
	Site   string
	Now    func() time.Time
}

// NewUploads makes Uploads.
func NewUploads(d UploadsDeps) *Uploads {
	return &Uploads{
		db: d.DB, files: d.Files, now: d.Now,
		links: links{secret: d.Secret, site: strings.TrimSuffix(d.Site, "/")},
	}
}

// Ticket is where and how to upload a file: a PUT of its bytes to URL, with
// Headers, before ExpiresAt.
type Ticket struct {
	ID        uuid.UUID
	Key       string
	Kind      string
	URL       string
	Headers   map[string]string
	ExpiresAt time.Time
	// Stored says that it is in storage already, and needn't be sent again.
	Stored bool
}

// Prepare records the files that a driver is about to upload, or finds those
// recorded already with the same content, and says where to PUT each.
func (u *Uploads) Prepare(ctx context.Context, by identity.Actor, files []domain.File) ([]Ticket, error) {
	if err := domain.CheckFiles(files); err != nil {
		return nil, err
	}
	until := u.now().Add(linkFor).Truncate(time.Second)
	tickets := make([]Ticket, len(files))
	for i, f := range files {
		contentType, extension := domain.TypeOf(f.Kind)
		row, err := store.New(u.db).PrepareUpload(ctx, store.PrepareUploadParams{
			TenantID: by.TenantID, DriverID: by.UserID, Kind: f.Kind,
			// Prefixed by the company, as every key is (docs/architecture.md,
			// section 8).
			StorageKey:  fmt.Sprintf("%s/uploads/%s/%s%s", by.TenantID, by.UserID, uuid.New(), extension),
			ContentType: contentType, SizeBytes: f.Size, Md5: f.MD5,
		})
		if err != nil {
			return nil, fmt.Errorf("record an upload: %w", err)
		}
		if tickets[i], err = u.ticket(ctx, row, until); err != nil {
			return nil, err
		}
	}
	return tickets, nil
}

// ticket is where to PUT a file: storage itself when it can presign, the API's own
// URL otherwise.
func (u *Uploads) ticket(ctx context.Context, row store.Upload, until time.Time) (Ticket, error) {
	digest, err := hex.DecodeString(row.Md5)
	if err != nil {
		return Ticket{}, fmt.Errorf("the MD5 of upload %s: %w", row.ID, err)
	}
	ticket := Ticket{
		ID: row.ID, Key: row.StorageKey, Kind: row.Kind, ExpiresAt: until, Stored: row.StoredAt != nil,
		Headers: map[string]string{
			"Content-Type": row.ContentType,
			"Content-MD5":  base64.StdEncoding.EncodeToString(digest),
		},
	}
	presigner, ok := u.files.(storage.Presigner)
	if !ok {
		ticket.URL = u.links.to(row.TenantID, row.ID, until)
		return ticket, nil
	}
	ticket.URL, err = presigner.PutURL(ctx, row.StorageKey, storage.Put{
		ContentType: row.ContentType, MD5: digest, Expires: until.Sub(u.now()),
	})
	if err != nil {
		return Ticket{}, fmt.Errorf("presign an upload: %w", err)
	}
	return ticket, nil
}

var (
	errBadLink = apperror.Forbidden("This upload link isn't valid or has expired. Ask for a new one.")
	errAnother = apperror.Invalid("file",
		"The file isn't the one announced: its size or MD5 differs. Ask for a new link if it changed.")
)

// Sent is a file PUT to the API's own URL.
type Sent struct {
	ID          uuid.UUID
	Token       string
	ContentType string
	Body        io.Reader
}

// Receive stores a file PUT to the API's own URL, once it is known to be the one
// that the URL was given for.
func (u *Uploads) Receive(ctx context.Context, sent Sent) error {
	tenantID, ok := u.links.company(sent.Token, sent.ID, u.now())
	if !ok {
		return errBadLink
	}
	row, err := store.New(u.db).GetUpload(ctx, store.GetUploadParams{TenantID: tenantID, ID: sent.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return errBadLink
	}
	if err != nil {
		return fmt.Errorf("find an upload: %w", err)
	}
	if claimed, _, _ := strings.Cut(sent.ContentType, ";"); strings.TrimSpace(claimed) != row.ContentType {
		return apperror.Invalid("content_type", "Send it as "+row.ContentType+".")
	}
	content, err := io.ReadAll(io.LimitReader(sent.Body, row.SizeBytes+1))
	if err != nil {
		return fmt.Errorf("read an upload: %w", err)
	}
	if int64(len(content)) != row.SizeBytes || digestOf(content) != row.Md5 {
		return errAnother
	}
	// What it is, not only what it is called.
	if http.DetectContentType(content) != row.ContentType {
		return apperror.Invalid("file",
			"The file isn't a "+strings.TrimPrefix(row.ContentType, "image/")+" image.")
	}
	if _, err := u.files.Upload(ctx, row.StorageKey, bytes.NewReader(content), row.ContentType); err != nil {
		return fmt.Errorf("store an upload: %w", err)
	}
	return u.markStored(ctx, row)
}

// digestOf is a file's MD5, in hex.
func digestOf(content []byte) string {
	sum := md5.Sum(content) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

func (u *Uploads) markStored(ctx context.Context, row store.Upload) error {
	err := store.New(u.db).MarkUploadStored(ctx, store.MarkUploadStoredParams{TenantID: row.TenantID, ID: row.ID})
	if err != nil {
		return fmt.Errorf("record that an upload is stored: %w", err)
	}
	return nil
}

// errNotStored is a file named before it reached storage: the app sends it again,
// or sends the delivery again later.
var errNotStored = errors.New("the file isn't in storage yet")

// find is a file that the driver uploaded, by its key, for a delivery that names it:
// theirs, of this kind, and in storage, or errNotStored when it hasn't reached
// storage yet.
func (u *Uploads) find(ctx context.Context, by identity.Actor, kind, key string) (store.Upload, error) {
	row, err := store.New(u.db).GetDriverUploadByKey(ctx, store.GetDriverUploadByKeyParams{
		TenantID: by.TenantID, DriverID: by.UserID, StorageKey: key,
	})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && row.Kind != kind {
		return store.Upload{}, apperror.Invalid(kind, "No such "+kind+" was uploaded by you.")
	}
	if err != nil {
		return store.Upload{}, fmt.Errorf("find an uploaded file: %w", err)
	}
	if row.StoredAt != nil {
		return row, nil
	}
	// Put straight into storage: there if storage has it.
	file, err := u.files.Download(ctx, row.StorageKey)
	if errors.Is(err, storage.ErrFileNotFound) {
		return store.Upload{}, errNotStored
	}
	if err != nil {
		return store.Upload{}, fmt.Errorf("look for an uploaded file in storage: %w", err)
	}
	if err := file.Close(); err != nil {
		return store.Upload{}, fmt.Errorf("look for an uploaded file in storage: %w", err)
	}
	return row, u.markStored(ctx, row)
}

// Expire removes the uploads that no delivery has used for too long, and their
// files, and says how many.
func (u *Uploads) Expire(ctx context.Context) (int, error) {
	keys, err := store.New(u.db).DeleteUnusedUploads(ctx, u.now().Add(-uploadsKeptFor))
	if err != nil {
		return 0, fmt.Errorf("remove the unused uploads: %w", err)
	}
	for _, key := range keys {
		if err := u.files.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrFileNotFound) {
			return len(keys), fmt.Errorf("delete %s: %w", key, err)
		}
	}
	return len(keys), nil
}

// TenantKeys are a company's files, read within the transaction that deletes it, to
// be removed from storage once it commits. Their rows go with it.
func (u *Uploads) TenantKeys(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]string, error) {
	keys, err := store.New(conn).ListTenantUploadKeys(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list a company's uploads: %w", err)
	}
	return keys, nil
}
