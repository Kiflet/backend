package database

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestUnstorable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"a NUL character", fmt.Errorf("save: %w", &pgconn.PgError{Code: "22021"}), true},
		{"a NUL character in JSON", &pgconn.PgError{Code: "22P05"}, true},
		{"a value already in use", &pgconn.PgError{Code: "23505"}, false},
		{"a fault that isn't Postgres's", errors.New("connection reset"), false},
		{"none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Unstorable(tc.err); got != tc.want {
				t.Errorf("Unstorable is %t, want %t", got, tc.want)
			}
		})
	}
}
