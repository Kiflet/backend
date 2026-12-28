package web

import (
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var errBadID = errors.New("malformed id")

// pathID parses a UUID route parameter.
func pathID(r *http.Request, name string) (pgtype.UUID, error) {
	return parseID(chi.URLParam(r, name))
}

func parseID(s string) (pgtype.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}, errBadID
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}

// toTime unwraps the time representations templates receive.
func toTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, !t.IsZero()
	case *time.Time:
		if t == nil {
			return time.Time{}, false
		}
		return *t, !t.IsZero()
	case pgtype.Timestamptz:
		return t.Time, t.Valid
	case pgtype.Date:
		return t.Time, t.Valid
	}
	return time.Time{}, false
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	case *int32:
		if n == nil {
			return 0
		}
		return float64(*n)
	case *float64:
		if n == nil {
			return 0
		}
		return *n
	case *float32: // a position's, kept to two places
		if n == nil {
			return 0
		}
		return math.Round(float64(*n)*100) / 100
	case pgtype.Numeric:
		f, err := n.Float64Value()
		if err != nil || !f.Valid {
			return 0
		}
		return f.Float64
	}
	return 0
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
