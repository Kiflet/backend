package app

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Abay Logistics PLC":   "abay-logistics-plc",
		"  Selam  & Sons  ":    "selam-sons",
		"ሰላም ትራንስፖርት":          "company",
		"Tana Freight (Bahir)": "tana-freight-bahir",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

// conn answers each query for one row with the next of its errors (nil is a
// row, left empty), and keeps what was asked.
type conn struct {
	database.Conn
	answers []error
	asked   [][]any
}

func (c *conn) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	c.asked = append(c.asked, args)
	err := c.answers[0]
	c.answers = c.answers[1:]
	return row{err}
}

type row struct{ err error }

func (r row) Scan(...any) error { return r.err }

func TestACompanyThatIsntThereIsNotFound(t *testing.T) {
	broken := errors.New("the connection broke")
	for name, read := range map[string]func(c *conn) error{
		"read": func(c *conn) error {
			_, err := New().Get(t.Context(), c, pgtype.UUID{})
			return err
		},
		"read to change it": func(c *conn) error {
			_, err := New().ForUpdate(t.Context(), c, pgtype.UUID{})
			return err
		},
		"changed": func(c *conn) error {
			_, _, err := New().UpdateSettings(t.Context(), c, pgtype.UUID{}, tenancy.Settings{})
			return err
		},
	} {
		if err := read(&conn{answers: []error{pgx.ErrNoRows}}); !apperror.IsNotFound(err) {
			t.Errorf("%s: %v, want not found", name, err)
		}
		if err := read(&conn{answers: []error{broken}}); !errors.Is(err, broken) {
			t.Errorf("%s on a broken connection: %v", name, err)
		}
	}
}

func TestATakenAddressGetsDigits(t *testing.T) {
	c := &conn{answers: []error{pgx.ErrNoRows, nil}}
	if _, err := New().Create(t.Context(), c, tenancy.NewCompany{Name: "Selam & Sons"}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{`^selam-sons$`, `^selam-sons-\d{4}$`} {
		if slug, _ := c.asked[i][1].(string); !regexp.MustCompile(want).MatchString(slug) {
			t.Errorf("attempt %d: %q, want %s", i+1, slug, want)
		}
	}

	// It gives up after a few, rather than trying for ever.
	taken := &conn{answers: []error{pgx.ErrNoRows, pgx.ErrNoRows, pgx.ErrNoRows, pgx.ErrNoRows, pgx.ErrNoRows, pgx.ErrNoRows}}
	if _, err := New().Create(t.Context(), taken, tenancy.NewCompany{Name: "Selam"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("every address taken: %v", err)
	}
}
