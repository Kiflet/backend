package service

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/platform/database"
)

// errEmptyUUID is returned by parseUUID for an empty identifier, which is
// distinct from a malformed one: callers that treat a missing ID as optional
// can check for it explicitly.
var errEmptyUUID = errors.New("empty uuid")

// parseUUID reads an ID, and says when it isn't one. Prefer it to toUUID
// wherever the ID came from a client: a wrong ID is then their mistake, not
// a fault from the database.
func parseUUID(s string) (uuid.UUID, error) {
	if s == "" {
		return uuid.Nil, errEmptyUUID
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid uuid %q: %w", s, err)
	}
	return id, nil
}

// toUUID reads an ID: uuid.Nil, no ID, for anything that isn't one.
func toUUID(s string) uuid.UUID {
	id, err := parseUUID(s)
	if err != nil {
		return uuid.Nil
	}
	return id
}

func toText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (c *core) formatWhen(t time.Time) string {
	return t.In(c.cfg.Location).Format("Mon 2 Jan 15:04")
}

// truncate is s, or its first n letters when it is longer.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// toNumeric converts a float to pgtype.Numeric, preserving zero.
//
// pgtype.Numeric.Scan accepts only strings and nil — handed a float64 it always
// returns "cannot scan float64" — so the value must be formatted first. Getting
// this wrong wrote NULL for every reading that passed through it.
//
// Zero is preserved because for telemetry it is a real measurement: a parked
// truck genuinely reports a speed of 0. Use toNumericOmitZero where zero instead
// means "not supplied".
func toNumeric(f float64) pgtype.Numeric {
	// Postgres NUMERIC accepts NaN, so Scan would happily store it. A NaN reading
	// from a bad GPS fix would then propagate through every AVG() over the
	// column, so drop it to NULL instead. Infinity is rejected by Scan itself.
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return pgtype.Numeric{}
	}

	var n pgtype.Numeric
	if err := n.Scan(strconv.FormatFloat(f, 'f', -1, 64)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}

// toNumericOmitZero converts a float to pgtype.Numeric, mapping zero to NULL.
// Use it for optional quantities where zero and "unspecified" are the same
// thing, such as cargo weight and value.
func toNumericOmitZero(f float64) pgtype.Numeric {
	if f == 0 {
		return pgtype.Numeric{}
	}
	return toNumeric(f)
}

func toInt32Ptr(i int) *int32 {
	if i == 0 {
		return nil
	}
	v := int32(i)
	return &v
}

// numericFloat reads a pgtype.Numeric as a float, with ok false for NULL.
//
// The previous helper called Numeric.Scan(&f), which scans *into* the Numeric
// rather than out of it, so every accuracy, speed and mismatch distance the API
// returned was zero.
func numericFloat(n pgtype.Numeric) (float64, bool) {
	if !n.Valid {
		return 0, false
	}
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0, false
	}
	return f.Float64, true
}

// numericOr reads a pgtype.Numeric as a float, defaulting NULL to zero.
func numericOr(n pgtype.Numeric) float64 {
	f, _ := numericFloat(n)
	return f
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func ptr[T any](v T) *T { return &v }

func uuidString(u uuid.UUID) string {
	if u == uuid.Nil {
		return ""
	}
	return u.String()
}

// pageBounds converts a 1-based page into LIMIT/OFFSET, bounding the page size.
func pageBounds(page, perPage int) (limit, offset int32) {
	return database.Page(page, perPage)
}
