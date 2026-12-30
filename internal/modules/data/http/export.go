package http

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
	"github.com/kiflet/backend/pkg/logger"
)

// ExportData is everything that the company holds, as one ZIP.
func (h *Handler) ExportData(
	ctx context.Context, _ api.ExportDataRequestObject,
) (api.ExportDataResponseObject, error) {
	by := identity.ActorFrom(ctx)
	all, err := h.Exports.Export(ctx, by)
	if err != nil {
		return nil, err
	}
	c := contentsOf(all, h.Zone)
	c.readme = h.readme(all, by.Name)
	name := fmt.Sprintf("%s-data-%s.zip", slug(strings.ToLower(all.Company)), all.At.In(h.Zone).Format(time.DateOnly))
	return download(func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
		if err := h.write(ctx, w, c); err != nil {
			return apihttp.Unfinished(fmt.Errorf("a company's download: %w", err))
		}
		return nil
	}), nil
}

// download is written as it is sent, since a large company's doesn't fit in memory.
type download func(w http.ResponseWriter) error

// VisitExportDataResponse writes it.
func (d download) VisitExportDataResponse(w http.ResponseWriter) error { return d(w) }

func (h *Handler) write(ctx context.Context, w io.Writer, c contents) error {
	z := zip.NewWriter(w)
	if err := add(z, "README.txt", strings.NewReader(c.readme)); err != nil {
		return err
	}
	for _, t := range c.tables {
		if err := t.write(z); err != nil {
			return err
		}
	}
	for _, f := range c.files {
		if err := h.addStored(ctx, z, f); err != nil {
			return err
		}
	}
	return z.Close()
}

// addStored adds a picture or a document. One that storage has lost shouldn't cost the
// company the rest.
func (h *Handler) addStored(ctx context.Context, z *zip.Writer, f stored) error {
	from, err := h.Exports.Open(ctx, f.key)
	if err != nil {
		h.Log.WarnContext(ctx, "a stored file is missing from a download", logger.Err(err), slog.String("key", f.key))
		return nil
	}
	defer from.Close() //nolint:errcheck // it was only read
	return add(z, f.name, from)
}

func add(z *zip.Writer, name string, body io.Reader) error {
	w, err := z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, body)
	return err
}

// table is one of the ZIP's spreadsheets.
type table struct {
	name    string
	columns []string
	rows    [][]string
}

func (t table) write(z *zip.Writer) error {
	w, err := z.Create(t.name)
	if err != nil {
		return err
	}
	file, err := spreadsheet.New(w, t.columns...)
	if err != nil {
		return err
	}
	for _, row := range t.rows {
		if err := file.Row(row...); err != nil {
			return err
		}
	}
	return file.Close()
}

// slug makes a name safe in a file's name: ASCII letters and digits, with a dash for the rest.
func slug(name string) string {
	other := func(r rune) bool {
		return r >= unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}
	if out := strings.Join(strings.FieldsFunc(name, other), "-"); out != "" {
		return out
	}
	return "company"
}
