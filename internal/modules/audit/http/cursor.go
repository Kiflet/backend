package http

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var errNoPlace = apperror.Invalid("after",
	"That isn't a place in the audit log. Leave it out to start from the newest.")

// cursor is a place in the log as the API sends it: opaque to the caller, who
// sends it back for the next page. There is none after the last.
func cursor(p *audit.Place) *string {
	if p == nil {
		return nil
	}
	at := strconv.FormatInt(p.At.UnixMicro(), 10) + "." + p.ID.String()
	return new(base64.RawURLEncoding.EncodeToString([]byte(at)))
}

// placeAt reads a cursor; without one it is the newest.
func placeAt(cursor *string) (audit.Place, error) {
	if cursor == nil || *cursor == "" {
		return audit.Place{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil {
		return audit.Place{}, errNoPlace
	}
	at, id, _ := strings.Cut(string(raw), ".")
	micros, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return audit.Place{}, errNoPlace
	}
	recorded, err := uuid.Parse(id)
	if err != nil {
		return audit.Place{}, errNoPlace
	}
	return audit.Place{At: time.UnixMicro(micros), ID: recorded}, nil
}
