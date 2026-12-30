package web

import (
	"archive/zip"
	"encoding/csv"

	"github.com/kiflet/backend/internal/modules/shipments"
)

func writeCSV(zw *zip.Writer, name string, header []string, n int, row func(int) []string) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	// A byte-order mark, so Excel reads Amharic names as UTF-8.
	if _, err := w.Write([]byte("\ufeff")); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	for i := range n {
		_ = cw.Write(row(i))
	}
	cw.Flush()
	return cw.Error()
}

// pieces writes an export's piece count, which comes as 0 and "" when there
// is none.
func pieces(n int32, unit string) string {
	return shipments.PiecesText(&n, &unit)
}
