package domain

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Booking many shipments from a spreadsheet (FR-013 AC-013.1). Every row of the
// file is checked before anything is booked, and nothing is booked unless every
// row passes: a file half booked can't be sent again without booking that half
// twice.

const (
	// MaxImportRows is the most shipments that one file may book.
	MaxImportRows = 200
	// MaxImportBytes is the most a file may be.
	MaxImportBytes = 512 << 10
)

// byteOrderMark has Excel read a file as UTF-8.
const byteOrderMark = "\xEF\xBB\xBF"

// Import is an import file as it was read, every row checked.
type Import struct {
	Rows []ImportRow
	// Ignored are the headings of the columns that an import doesn't read.
	Ignored []string
	// Bad is how many of the rows can't be booked.
	Bad int
}

// ImportRow is one shipment of an import file.
type ImportRow struct {
	// Line is its line in the file, whose headings are line 1.
	Line    int
	Booking Booking
	// Details are the booking's, checked, when it has no Problems.
	Details Details
	// Problems are all the reasons that it can't be booked.
	Problems []ImportProblem
}

// ImportProblem is one thing wrong with a row.
type ImportProblem struct {
	// Column is the heading of the column at fault, as ImportColumns spell it;
	// empty when it is of none.
	Column  string
	Message string
}

// ReadImport reads an import file and checks every row as the booking form would
// be. Its error is about the whole file; what is wrong with a row is in the row.
// Times are in zone.
func ReadImport(file []byte, zone *time.Location, now time.Time) (Import, error) {
	if len(file) > MaxImportBytes {
		return Import{}, fileError(fmt.Sprintf(
			"That file is too large. An import holds at most %d shipments.", MaxImportRows))
	}
	lines := csvReader(file)
	columns, ignored, err := readHeadings(lines)
	if err != nil {
		return Import{}, err
	}
	out := Import{Ignored: ignored}
	for line := 2; ; line++ {
		cells, err := lines.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Import{}, fileError(fmt.Sprintf(
				"Line %d can't be read as CSV: check its quotation marks.", line))
		}
		row, empty := readRow(columns, cells, zone)
		if empty {
			continue
		}
		row.Line = line
		if err := row.check(now); err != nil {
			return Import{}, err
		}
		if len(row.Problems) > 0 {
			out.Bad++
		}
		if out.Rows = append(out.Rows, row); len(out.Rows) > MaxImportRows {
			return Import{}, fileError(fmt.Sprintf(
				"An import holds at most %d shipments. Split the file and import each part.", MaxImportRows))
		}
	}
	if len(out.Rows) == 0 {
		return Import{}, fileError("That file has headings but no shipments under them.")
	}
	return out, nil
}

func fileError(message string) error { return apperror.Invalid("file", message) }

// csvReader reads a file as spreadsheets save it.
func csvReader(file []byte) *csv.Reader {
	file = bytes.TrimPrefix(file, []byte(byteOrderMark))
	headings, _, _ := bytes.Cut(file, []byte("\n"))
	r := csv.NewReader(bytes.NewReader(file))
	// Excel writes semicolons where the comma is the decimal mark.
	if bytes.Count(headings, []byte(";")) > bytes.Count(headings, []byte(",")) {
		r.Comma = ';'
	}
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.TrimLeadingSpace = true
	return r
}

// readHeadings reads a file's first line: which column each of its cells is, nil
// for one that an import doesn't read, and the headings of those.
func readHeadings(lines *csv.Reader) (columns []*ImportColumn, ignored []string, err error) {
	headings, err := lines.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil, fileError("That file is empty.")
	}
	if err != nil {
		return nil, nil, fileError("That file isn't CSV. " +
			"In a spreadsheet, save it as CSV (comma delimited) and choose it again.")
	}
	known := ImportColumns()
	columns = make([]*ImportColumn, len(headings))
	for i, heading := range headings {
		name := plain(heading)
		if name == "" {
			continue
		}
		at := slices.IndexFunc(known, func(c ImportColumn) bool {
			return c.is(name) && !slices.ContainsFunc(columns, c.same)
		})
		if at < 0 {
			ignored = append(ignored, strings.TrimSpace(heading))
			continue
		}
		columns[i] = &known[at]
	}
	var missing []string
	for _, c := range known {
		if c.Required && !slices.ContainsFunc(columns, c.same) {
			missing = append(missing, c.Name)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fileError("The first line must name the columns, and these are missing: " +
			strings.Join(missing, ", ") + ".")
	}
	return columns, ignored, nil
}

// readRow reads a line's cells into a booking. A line with nothing in the
// columns that are read is empty.
func readRow(columns []*ImportColumn, cells []string, zone *time.Location) (row ImportRow, empty bool) {
	empty = true
	for i, cell := range cells[:min(len(cells), len(columns))] {
		cell = strings.TrimSpace(cell)
		if cell == "" || columns[i] == nil {
			continue
		}
		empty = false
		if problem := columns[i].read(&row.Booking, cell, zone); problem != "" {
			row.Problems = append(row.Problems, ImportProblem{Column: columns[i].Name, Message: problem})
		}
	}
	return row, empty
}

// check checks the row as the booking form would be. A cell that couldn't be read
// is at fault already, and isn't checked again.
func (r *ImportRow) check(now time.Time) error {
	var err error
	if r.Details, err = r.Booking.Check(now); err == nil {
		return nil
	}
	refused, ok := apperror.As(err)
	if !ok {
		return err
	}
	faults := refused.FieldMessages()
	for _, c := range ImportColumns() {
		message, bad := faults[c.field]
		unread := slices.ContainsFunc(r.Problems, func(p ImportProblem) bool { return p.Column == c.Name })
		if bad && !unread {
			r.Problems = append(r.Problems, ImportProblem{Column: c.Name, Message: message})
		}
		delete(faults, c.field)
	}
	for _, message := range faults { // of no column: there are none today
		r.Problems = append(r.Problems, ImportProblem{Message: message})
	}
	return nil
}

// plain is a heading's letters and digits, in lower case, so that "Weight (kg)",
// "weight_kg" and "WEIGHT KG" are one.
func plain(heading string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, heading)
}

// ImportTemplate is a file to start from: the headings, and one row as an
// example.
func ImportTemplate() []byte {
	columns := ImportColumns()
	names, example := make([]string, len(columns)), make([]string, len(columns))
	for i, c := range columns {
		names[i], example[i] = c.Name, c.example
	}
	var b bytes.Buffer
	b.WriteString(byteOrderMark)
	w := csv.NewWriter(&b)
	_ = w.WriteAll([][]string{names, example}) //nolint:errcheck // a buffer takes everything
	return b.Bytes()
}
