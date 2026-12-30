package http

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// ListShipmentDocuments is the documents kept with a load.
func (h *Handler) ListShipmentDocuments(
	ctx context.Context, r api.ListShipmentDocumentsRequestObject,
) (api.ListShipmentDocumentsResponseObject, error) {
	tenantID := identity.ActorFrom(ctx).TenantID
	found, err := h.bookings.Find(ctx, tenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	kept, err := h.papers.Documents(ctx, tenantID, found.ID)
	if err != nil {
		return nil, err
	}
	out := api.ListShipmentDocuments200JSONResponse{
		Documents: make([]api.ShipmentDocument, len(kept)),
		Kinds:     apihttp.Codes(text.KindDocument, domain.DocumentKinds),
		MaxBytes:  domain.MaxDocumentBytes, Most: domain.MaxDocumentsPerLoad,
	}
	for i, d := range kept {
		out.Documents[i] = documentOf(found.ID, d)
	}
	return out, nil
}

func documentOf(load uuid.UUID, d app.Document) api.ShipmentDocument {
	return api.ShipmentDocument{
		Id: d.ID, Name: d.Name, Kind: apihttp.Code(text.KindDocument, d.Kind),
		ContentType: d.ContentType, SizeBytes: d.SizeBytes, AddedAt: d.AddedAt.UTC(), AddedBy: d.AddedBy,
		Url: "/api/v1/shipments/" + load.String() + "/documents/" + d.ID.String(),
	}
}

// AddShipmentDocument keeps a file with a load.
func (h *Handler) AddShipmentDocument(
	ctx context.Context, r api.AddShipmentDocumentRequestObject,
) (api.AddShipmentDocumentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(r.Body)
	if apihttp.TooLarge(err) {
		return nil, &apperror.Error{
			Kind:    apperror.KindTooLarge,
			Message: "The file is larger than 10 MB. Scan it at a lower resolution, or split it.",
		}
	}
	if err != nil {
		return nil, apperror.Invalid("", "The request body could not be read.")
	}
	added, err := h.papers.AddDocument(ctx, by, app.Upload{
		Load: found.ID, Kind: database.OrZero(r.Params.Kind), Name: database.OrZero(r.Params.Name), Content: content,
	})
	if err != nil {
		return nil, err
	}
	return api.AddShipmentDocument201JSONResponse(documentOf(found.ID, added)), nil
}

// GetShipmentDocument is a document's file, to be shown or to be saved.
func (h *Handler) GetShipmentDocument(
	ctx context.Context, r api.GetShipmentDocumentRequestObject,
) (api.GetShipmentDocumentResponseObject, error) {
	tenantID := identity.ActorFrom(ctx).TenantID
	found, err := h.bookings.Find(ctx, tenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	id, err := partOf(r.Document, "Document not found.")
	if err != nil {
		return nil, err
	}
	shown := "inline"
	switch database.OrZero(r.Params.Download) {
	case "", "false":
	case "true":
		shown = "attachment"
	default:
		return nil, apperror.Invalid("download", "Send true or false.")
	}
	document, file, err := h.papers.OpenDocument(ctx, tenantID, found.ID, id)
	if err != nil {
		return nil, err
	}
	return documentFile{document: document, content: file, shown: shown}, nil
}

// partOf is the ID of something kept with a load, in the path. There is nothing
// by one that can't be read.
func partOf(id, missing string) (uuid.UUID, error) {
	part, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, apperror.NotFound(missing)
	}
	return part, nil
}

// documentFile is the answer with a document's file. A browser may keep it for an
// hour: a document never changes.
type documentFile struct {
	document app.Document
	content  io.ReadCloser
	shown    string // inline, or attachment for one to save
}

// VisitGetShipmentDocumentResponse writes the file.
func (f documentFile) VisitGetShipmentDocumentResponse(w http.ResponseWriter) error {
	defer f.content.Close()
	h := w.Header()
	h.Set("Content-Type", f.document.ContentType)
	h.Set("Content-Length", strconv.Itoa(f.document.SizeBytes))
	h.Set("Content-Disposition", mime.FormatMediaType(f.shown, map[string]string{"filename": f.document.Name}))
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("X-Content-Type-Options", "nosniff")
	// A PDF shown in the browser runs no script of its own.
	h.Set("Content-Security-Policy",
		"default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; object-src 'self'; sandbox")
	if _, err := io.Copy(w, f.content); err != nil {
		return apihttp.Unfinished(err)
	}
	return nil
}

// DeleteShipmentDocument removes a document and its file.
func (h *Handler) DeleteShipmentDocument(
	ctx context.Context, r api.DeleteShipmentDocumentRequestObject,
) (api.DeleteShipmentDocumentResponseObject, error) {
	by := identity.ActorFrom(ctx)
	found, err := h.bookings.Find(ctx, by.TenantID, r.Ref)
	if err != nil {
		return nil, err
	}
	id, err := partOf(r.Document, "Document not found.")
	if err != nil {
		return nil, err
	}
	if err := h.papers.RemoveDocument(ctx, by, found.ID, id); err != nil {
		return nil, err
	}
	return api.DeleteShipmentDocument200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
