// Package migrations embeds the SQL schema migrations so the server can apply
// them at startup.
package migrations

import (
	"embed"
	"strconv"
	"strings"
)

// FS holds the goose migration files.
//
//go:embed *.sql
var FS embed.FS

// Latest is the version of the newest, which this build's database is at.
func Latest() (int64, error) {
	files, err := FS.ReadDir(".")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, f := range files {
		number, _, _ := strings.Cut(f.Name(), "_")
		version, err := strconv.ParseInt(number, 10, 64)
		if err != nil {
			return 0, err
		}
		latest = max(latest, version)
	}
	return latest, nil
}
