package http

import (
	"context"
	"fmt"
	"io"
	"net/http"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// GetImportGuide is what a file of loads to book holds.
func (h *Handler) GetImportGuide(
	ctx context.Context, _ api.GetImportGuideRequestObject,
) (api.GetImportGuideResponseObject, error) {
	company, err := h.imports.Company(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	columns := domain.ImportColumns()
	out := api.GetImportGuide200JSONResponse{
		Columns: make([]api.ImportColumn, len(columns)),
		MaxRows: domain.MaxImportRows, TextsCustomer: company.SMSOnCreated,
	}
	for i, c := range columns {
		out.Columns[i] = api.ImportColumn{Name: c.Name, Required: c.Required, Help: c.Help}
	}
	return out, nil
}

// template is the file to start an import from.
type template struct{}

// VisitDownloadImportTemplateResponse writes it. It is the same for everyone, and
// may be kept.
func (template) VisitDownloadImportTemplateResponse(w http.ResponseWriter) error {
	w.Header().Del("Cache-Control")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="shipments-import.csv"`)
	_, err := w.Write(domain.ImportTemplate())
	return err
}

// DownloadImportTemplate is a file to start an import from.
func (*Handler) DownloadImportTemplate(
	context.Context, api.DownloadImportTemplateRequestObject,
) (api.DownloadImportTemplateResponseObject, error) {
	return template{}, nil
}

// CheckImport says what is wrong with each row of a file, and books nothing.
func (h *Handler) CheckImport(
	_ context.Context, r api.CheckImportRequestObject,
) (api.CheckImportResponseObject, error) {
	file, err := readFile(r.Body)
	if err != nil {
		return nil, err
	}
	read, err := h.imports.CheckImport(file)
	if err != nil {
		return nil, err
	}
	out := api.CheckImport200JSONResponse{
		Bad: read.Bad, Rows: make([]api.ImportLine, len(read.Rows)),
		IgnoredColumns: append([]string{}, read.Ignored...),
	}
	for i, row := range read.Rows {
		out.Rows[i] = lineOf(row)
	}
	return out, nil
}

func lineOf(row domain.ImportRow) api.ImportLine {
	b := row.Booking
	line := api.ImportLine{
		Line: row.Line, Origin: b.Origin.Town,
		Destination: b.Destination.Town, DestinationAddress: b.Destination.Address,
		Customer: b.Customer.Name, CustomerPhone: b.Customer.Phone,
		Receiver: b.Receiver.Name, ReceiverPhone: b.Receiver.Phone,
		Cargo: b.Cargo.Description, WeightKg: b.Cargo.WeightKg, PlannedPickup: apihttp.UTC(b.Pickup),
		Problems: make([]api.ImportProblem, len(row.Problems)),
	}
	for i, p := range row.Problems {
		line.Problems[i] = api.ImportProblem{Column: database.OrNull(p.Column), Message: p.Message}
	}
	return line
}

// ConfirmImport books every row of a file, or none of them.
func (h *Handler) ConfirmImport(
	ctx context.Context, r api.ConfirmImportRequestObject,
) (api.ConfirmImportResponseObject, error) {
	file, err := readFile(r.Body)
	if err != nil {
		return nil, err
	}
	booked, err := h.imports.BookImport(ctx, identity.ActorFrom(ctx), file)
	if err != nil {
		return nil, err
	}
	out := api.ConfirmImport201JSONResponse{Booked: len(booked), Shipments: make([]api.ShipmentRef, len(booked))}
	for i, sh := range booked {
		out.Shipments[i] = api.ShipmentRef{Id: sh.ID, TrackingNumber: sh.TrackingNumber}
	}
	return out, nil
}

// readFile is the file that a request sends, which the router bounds to
// domain.MaxImportBytes.
func readFile(body io.Reader) ([]byte, error) {
	file, err := io.ReadAll(body)
	switch {
	case apihttp.TooLarge(err):
		return nil, &apperror.Error{Kind: apperror.KindTooLarge, Message: fmt.Sprintf(
			"That file is too large. An import holds at most %d shipments.", domain.MaxImportRows)}
	case err != nil:
		return nil, apperror.Invalid("", "The request body could not be read.")
	case len(file) == 0:
		return nil, apperror.Invalid("file", "Choose a CSV file.")
	default:
		return file, nil
	}
}
