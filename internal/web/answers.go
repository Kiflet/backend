package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// apiFailure is the API's error (docs/architecture.md, section 11,
// "Conventions"): a code in lowercase snake case, the message, every
// invalid field with its message, and the request's ID, as in its
// X-Request-Id, to quote when asking for help.
type apiFailure struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
}

// notFound answers for an address nothing here has.
func notFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	http.NotFound(w, r)
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	writeJSON(w, status, map[string]apiFailure{"error": {Code: code, Message: msg, RequestID: chimw.GetReqID(r.Context())}})
}

func (s *Server) apiError(w http.ResponseWriter, r *http.Request, err error) {
	s.apiErrorIn(w, r, text.English, err)
}

// apiErrorIn is apiError in the reader's language, for the errors that have
// words in it.
func (s *Server) apiErrorIn(w http.ResponseWriter, r *http.Request, lang string, err error) {
	if de, ok := service.AsError(err); ok {
		msg, fields := message(lang, de), de.FieldMessages()
		if msg != de.Message && de.Field != "" {
			fields = map[string]string{de.Field: msg}
		}
		writeJSON(w, de.Kind.HTTPStatus(), map[string]apiFailure{"error": {
			Code: de.APICode(), Message: msg, Fields: fields, RequestID: chimw.GetReqID(r.Context()),
		}})
		return
	}
	s.log.ErrorContext(r.Context(), "api request failed", logger.Err(err), slog.String("path", logPath(r)))
	msg := "Something went wrong on our side. Please try again."
	if lang != text.English {
		msg = text.T(lang, "error.internal_detail")
	}
	writeJSONError(w, r, http.StatusInternalServerError, "internal", msg)
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if tooLarge(err) {
			return errTooLarge
		}
		return &service.Error{Kind: service.KindInvalid, Message: "The request body is not valid JSON."}
	}
	return nil
}

// errTooLarge is a body past the limit: 413, so the driver app halves its
// batches (docs/architecture.md, section 11, "The driver sync").
var errTooLarge = &service.Error{Kind: service.KindTooLarge, Message: "The request is larger than the server takes. Send less at a time."}

func tooLarge(err error) bool {
	var e *http.MaxBytesError
	return errors.As(err, &e)
}

// message is a domain error's message in lang, for the errors that have
// one there.
func message(lang string, e *service.Error) string {
	if e.Key != "" && lang != text.English {
		return text.T(lang, e.Key)
	}
	return e.Message
}
