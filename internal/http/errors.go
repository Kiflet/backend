package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
)

// Failure is the API's error (docs/architecture.md, section 11,
// "Conventions"): a code in lowercase snake case, the message, every invalid
// field with its message, and the request's ID, as in its X-Request-Id, to
// quote when asking for help.
type Failure struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
}

// ErrTooLarge is a body past the limit: 413, so the driver app halves its
// batches (docs/architecture.md, section 11, "The driver sync").
var ErrTooLarge = &apperror.Error{
	Kind: apperror.KindTooLarge, Message: "The request is larger than the server takes. Send less at a time.",
}

// MaxBody is the most that a request of a company's own system, or one of the
// dashboard's for the same operations, may send. A booking is about a kilobyte.
const MaxBody = 64 << 10

// errPastMaxBody is a body past MaxBody. An integration sends one thing at a
// time, and is told the limit.
var errPastMaxBody = &apperror.Error{
	Kind: apperror.KindTooLarge, Message: "The request body is larger than the API takes (64 KB).",
}

// errUnstorable is a text the database can't keep. Which it was, the database
// doesn't say.
var errUnstorable = &apperror.Error{
	Kind: apperror.KindInvalid, Message: "A text has a character we can't keep. Remove it and try again.",
}

// WriteJSON answers with v, which no one between may keep.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) //nolint:errcheck // the client has gone: no one is left to tell
}

// WriteFailure answers with an error in the API's shape.
func WriteFailure(w http.ResponseWriter, r *http.Request, status int, f Failure) {
	f.RequestID = middleware.GetReqID(r.Context())
	WriteJSON(w, status, map[string]Failure{"error": f})
}

// Errors answers for what went wrong.
type Errors struct{ log *slog.Logger }

// unfinished is what stopped an answer that had begun.
type unfinished struct{ error }

func (u unfinished) Unwrap() error { return u.error }

// Unfinished is the error of an answer that had begun when it failed, as a long
// download may. It can only be cut off by then, so that a browser says that the
// download failed, rather than save a part of a file as if it were all of it.
func Unfinished(err error) error { return unfinished{err} }

// said is an error with the language to say it in.
type said struct {
	error
	lang string
}

func (s said) Unwrap() error { return s.error }

// In is err, to be said in lang: the language of the page that a customer reads,
// which only the operation knows. An error is said in English otherwise.
func In(lang string, err error) error { return said{error: err, lang: lang} }

// NewErrors makes it; faults of our own go to log.
func NewErrors(log *slog.Logger) Errors { return Errors{log: log} }

// Write answers with err: what the caller can act on, said in lang where it
// has words in it. Anything else is a fault of ours, whose details go to the
// log and not to the caller.
func (e Errors) Write(w http.ResponseWriter, r *http.Request, lang string, err error) {
	if in, ok := errors.AsType[said](err); ok {
		lang, err = in.lang, in.error
	}
	if cut, ok := errors.AsType[unfinished](err); ok {
		if r.Context().Err() == nil { // or whoever asked has gone, which is no fault
			e.log.ErrorContext(r.Context(), "answer cut off", logger.Err(cut.error), slog.String("path", LogPath(r)))
		}
		panic(http.ErrAbortHandler) // closes the connection, and net/http logs nothing more of it
	}
	known, ok := apperror.As(err)
	if !ok && database.Unstorable(err) {
		known, ok = errUnstorable, true
	}
	if !ok {
		e.log.ErrorContext(r.Context(), "api request failed", logger.Err(err), slog.String("path", LogPath(r)))
		msg := "Something went wrong on our side. Please try again."
		if lang != text.English {
			msg = text.T(lang, "error.internal_detail")
		}
		WriteFailure(w, r, http.StatusInternalServerError, Failure{Code: "internal", Message: msg})
		return
	}
	f := Failure{Code: known.APICode(), Message: known.Message, Fields: known.FieldMessages()}
	if known.Key != "" && lang != text.English {
		f.Message = text.T(lang, known.Key)
		if known.Field != "" {
			f.Fields = map[string]string{known.Field: f.Message}
		}
	}
	WriteFailure(w, r, known.Kind.HTTPStatus(), f)
}

// BodyError is what a caller is told about a body that couldn't be read. A body
// that says itself what is wrong with it (api.ShipmentBooking) is quoted.
func BodyError(err error) error {
	if e, ok := errors.AsType[*http.MaxBytesError](err); ok {
		if e.Limit == MaxBody {
			return errPastMaxBody
		}
		return ErrTooLarge
	}
	if known, ok := apperror.As(err); ok {
		return known
	}
	return apperror.Invalid("", "The request body is not valid JSON.")
}

// TooLarge says whether err is a body past its limit.
func TooLarge(err error) bool {
	_, ok := errors.AsType[*http.MaxBytesError](err)
	return ok
}

// LogPath is the request's path for the log. A link that works for whoever
// holds it (a password reset, an email confirmation, a customer's
// confirmation of a delivery) is logged as its route: a log is read by more
// people, and kept longer, than the link is for.
func LogPath(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); strings.Contains(p, "{token}") {
			return p
		}
	}
	return r.URL.Path
}
