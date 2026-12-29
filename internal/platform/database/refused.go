package database

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// Unstorable says whether err is Postgres refusing a text it can't keep: one
// with a NUL character, which JSON allows ("\u0000"), or with bytes that
// aren't UTF-8, which an address may have (?q=%ff). Whoever sent it has to
// change it: sent again, it is refused again.
func Unstorable(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return false
	}
	// The codes' names in Postgres are character_not_in_repertoire and
	// untranslatable_character.
	return pg.Code == "22021" || pg.Code == "22P05"
}
