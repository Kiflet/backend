// Package spreadsheet writes the files that people download to open in Excel:
// CSV, in the bytes that Excel reads as UTF-8.
package spreadsheet

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
)

// ByteOrderMark at the start of a file has Excel read it as UTF-8, and so
// Amharic as it was written.
const ByteOrderMark = "\ufeff"

// Writer writes one file.
type Writer struct{ csv *csv.Writer }

// New starts a file with the names of its columns.
func New(w io.Writer, columns ...string) (*Writer, error) {
	if _, err := io.WriteString(w, ByteOrderMark); err != nil {
		return nil, err
	}
	out := &Writer{csv: csv.NewWriter(w)}
	return out, out.Row(columns...)
}

// Row adds a row. What someone typed goes through Text.
func (w *Writer) Row(cells ...string) error { return w.csv.Write(cells) }

// Close sends on what is still held of the file. It doesn't close what the file
// is written to.
func (w *Writer) Close() error {
	w.csv.Flush()
	return w.csv.Error()
}

// Text is what someone typed, as a cell: a name that begins with "=" must not
// run as a formula when the file is opened.
func Text(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// Number is a number as a cell, which is empty for none.
func Number(f float64) string {
	if f == 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
