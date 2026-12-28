package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/idempotency"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
)

// replayedHeaders are the headers kept with a create's answer, beside its
// type.
var replayedHeaders = []string{"Location", "ETag"}

// Keys remember the first answer to each request sent with a key
// (idempotency.Keys).
type Keys interface {
	Begin(ctx context.Context, r idempotency.Request) (*idempotency.Response, error)
	Finish(ctx context.Context, r idempotency.Request, answer idempotency.Response) error
	Release(ctx context.Context, r idempotency.Request) error
}

// Replays has a create run once for each Idempotency-Key.
type Replays struct {
	keys   Keys
	errors Errors
	log    *slog.Logger
}

// NewReplays makes it.
func NewReplays(keys Keys, log *slog.Logger) Replays {
	return Replays{keys: keys, errors: NewErrors(log), log: log}
}

// Once runs next once for each company, caller and Idempotency-Key, for 24
// hours. The same request sent again gets the first answer, marked
// Idempotent-Replayed; the same key with another request is refused 422; and
// a request sent again while the first still runs, 409. Only a success is
// kept: a refused or failed request gives its key back, so it can be sent
// again, corrected or not.
func (p Replays) Once(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			next(w, r)
			return
		}
		req, err := keyedRequest(r, key)
		if err != nil {
			p.errors.Write(w, r, text.English, err)
			return
		}
		first, err := p.keys.Begin(r.Context(), req)
		switch {
		case err != nil:
			p.refuse(w, r, err)
		case first != nil:
			replay(w, first)
		default:
			p.run(w, r, req, next)
		}
	}
}

// keyedRequest is what identifies r. It reads the body, and leaves a copy for
// the handler.
func keyedRequest(r *http.Request, key string) (idempotency.Request, error) {
	body, err := io.ReadAll(r.Body)
	if TooLarge(err) {
		return idempotency.Request{}, ErrTooLarge
	}
	if err != nil {
		return idempotency.Request{}, apperror.Invalid("", "The request body could not be read.")
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	a := identity.ActorFrom(r.Context())
	caller := a.UserID
	if caller == uuid.Nil {
		caller = a.KeyID
	}
	return idempotency.Request{
		TenantID: a.TenantID, CallerID: caller, Key: key, Hash: idempotency.Hash(r.Method, r.URL.Path, body),
	}, nil
}

func (p Replays) refuse(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, idempotency.ErrReused):
		WriteFailure(w, r, http.StatusUnprocessableEntity,
			Failure{Code: "idempotency_key_reused", Message: err.Error()})
	case errors.Is(err, idempotency.ErrInFlight):
		WriteFailure(w, r, http.StatusConflict, Failure{Code: "idempotency_key_in_flight", Message: err.Error()})
	default:
		p.errors.Write(w, r, text.English, err)
	}
}

// replay sends the first answer again.
func replay(w http.ResponseWriter, first *idempotency.Response) {
	for name, v := range first.Headers {
		w.Header().Set(name, v)
	}
	w.Header().Set("Content-Type", first.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(first.Status)
	_, _ = w.Write(first.Body) //nolint:errcheck,gosec // the client has gone; it is our own answer, not a page
}

// run runs the request, and keeps its answer if it succeeds.
func (p Replays) run(w http.ResponseWriter, r *http.Request, req idempotency.Request, next http.HandlerFunc) {
	// The key is given back unless the answer is kept, a panic included;
	// either way after the client has gone, too.
	ctx := context.WithoutCancel(r.Context())
	kept := false
	defer func() {
		if kept {
			return
		}
		if err := p.keys.Release(ctx, req); err != nil {
			p.log.ErrorContext(ctx, "idempotency key not given back", logger.Err(err))
		}
	}()
	rec := &recorder{ResponseWriter: w, status: http.StatusOK}
	next(rec, r)
	if rec.status < 200 || rec.status > 299 {
		return
	}
	if err := p.keys.Finish(ctx, req, rec.answer()); err != nil {
		p.log.ErrorContext(ctx, "idempotent response not kept", logger.Err(err))
		return
	}
	kept = true
}

// recorder passes an answer through and keeps a copy of it.
type recorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	body        bytes.Buffer
	// instead, when set, is what is sent again in place of body
	// (KeepForReplays).
	instead []byte
}

// KeepForReplays has a create's request, sent again, answered with v: for an
// answer with something in it that is shown only once.
func KeepForReplays(w http.ResponseWriter, v any) {
	rec, ok := w.(*recorder)
	if !ok {
		return
	}
	if b, err := json.Marshal(v); err == nil {
		rec.instead = b
	}
}

// WriteHeader is http.ResponseWriter's.
func (w *recorder) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status, w.wroteHeader = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}

// Write is http.ResponseWriter's.
func (w *recorder) Write(b []byte) (int, error) {
	w.wroteHeader = true
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *recorder) answer() idempotency.Response {
	out := idempotency.Response{
		Status:      w.status,
		ContentType: w.Header().Get("Content-Type"),
		Body:        w.body.Bytes(),
		Headers:     map[string]string{},
	}
	if w.instead != nil {
		out.Body = w.instead
	}
	for _, name := range replayedHeaders {
		if v := w.Header().Get(name); v != "" {
			out.Headers[name] = v
		}
	}
	return out
}
