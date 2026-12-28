package web

import (
	"encoding/json"
	"net/http"
	"strings"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/platform/text"
)

// The answers of the operations still in this package, in the shape
// internal/http gives every operation's.

func writeJSON(w http.ResponseWriter, status int, v any) { apihttp.WriteJSON(w, status, v) }

// notFound answers for an address nothing here has.
func notFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	http.NotFound(w, r)
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	apihttp.WriteFailure(w, r, status, apihttp.Failure{Code: code, Message: msg})
}

func (s *Server) apiError(w http.ResponseWriter, r *http.Request, err error) {
	s.apiErrorIn(w, r, text.English, err)
}

// apiErrorIn is apiError in the reader's language, for the errors that have
// words in it.
func (s *Server) apiErrorIn(w http.ResponseWriter, r *http.Request, lang string, err error) {
	apihttp.NewErrors(s.log).Write(w, r, lang, err)
}

func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return apihttp.BodyError(err)
	}
	return nil
}
