// Package http is the API's HTTP layer: what every operation shares, done
// once each. A module implements its operations as methods of the interface
// generated from api/openapi/v1.yaml, with their request and answers as
// types; this package reads the request, writes the answer, and says what
// went wrong in the API's shape.
//
// The operations not rewritten yet are internal/web's, which mounts both
// kinds on one router (docs/rewrite.md, section 7).
package http

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// NotMoved stands for the operations that no module implements yet. The type
// that puts the modules' operations together embeds it to be the whole
// interface; internal/web serves those itself, and mounts none of these.
type NotMoved struct{ api.StrictServerInterface }

// Operations are the handlers of the operations ops implements, one method
// for each, for the router to mount.
func Operations(ops api.StrictServerInterface, errs Errors) *api.ServerInterfaceWrapper {
	fail := func(w http.ResponseWriter, r *http.Request, err error) { errs.Write(w, r, text.English, err) }
	return &api.ServerInterfaceWrapper{
		Handler: api.NewStrictHandlerWithOptions(ops, nil, api.StrictHTTPServerOptions{
			RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
				fail(w, r, BodyError(err))
			},
			ResponseErrorHandlerFunc: fail,
		}),
		HandlerMiddlewares: []api.MiddlewareFunc{noStore, inLanguage},
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			fail(w, r, paramError(r, err))
		},
	}
}

// noStore keeps an answer out of every cache; an operation whose answer may
// be kept says so in its headers.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type languageKey struct{}

// inLanguage keeps the language that the request asks for (Language).
func inLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lang := text.Accept(r.Header.Get("Accept-Language")); lang != "" {
			r = r.WithContext(context.WithValue(r.Context(), languageKey{}, lang))
		}
		next.ServeHTTP(w, r)
	})
}

// Language is the language that a request asks for the words of an answer's
// codes in: English, unless it asked for another that we have.
func Language(ctx context.Context) string {
	if lang, ok := ctx.Value(languageKey{}).(string); ok {
		return lang
	}
	return text.English
}

// paramError is what a caller is told about a parameter that can't be read.
// One in the path names a record there can't be.
func paramError(r *http.Request, err error) error {
	own, _ := r.Context().Value(refusalsKey{}).(map[string]error)
	if e, ok := errors.AsType[*api.InvalidParamFormatError](err); ok {
		if chi.URLParam(r, e.ParamName) != "" {
			return apperror.NotFound("Not found.")
		}
		return cmp.Or(own[e.ParamName], apperror.Invalid(e.ParamName, "This isn't a value it can have."))
	}
	if e, ok := errors.AsType[*api.RequiredParamError](err); ok {
		return cmp.Or(own[e.ParamName], apperror.Invalid(e.ParamName, "This is needed."))
	}
	if e, ok := errors.AsType[*api.TooManyValuesForParamError](err); ok {
		return apperror.Invalid(e.ParamName, "Send this once.")
	}
	return apperror.Invalid("", "The request could not be read.")
}

type refusalsKey struct{}

// Refusing answers for the parameters that are missing or can't be read with an operation's
// own errors, by the parameter's name, in place of the words for any.
func Refusing(with map[string]error, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), refusalsKey{}, with)))
	})
}

const (
	perPage    = 50
	maxPerPage = 100
)

// Page is which page a list is asked for, and its length: the first, of 50
// records, unless asked for another of at most 100.
func Page(page, size *int) (number, length int) {
	number, length = 1, perPage
	if page != nil {
		number = max(*page, 1)
	}
	if size != nil && *size > 0 && *size <= maxPerPage {
		length = *size
	}
	return number, length
}

// ReadablePages forgets a page or a page's length that isn't a number, so
// that the list answers with its first page rather than refusing the link.
func ReadablePages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		changed := false
		for _, name := range []string{"page", "per_page"} {
			if !q.Has(name) {
				continue
			}
			if _, err := strconv.Atoi(q.Get(name)); err != nil {
				q.Del(name)
				changed = true
			}
		}
		if changed {
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
		}
		next.ServeHTTP(w, r)
	})
}

// ReadableFlag passes over a parameter that is neither true nor false, instead of refusing
// the request for it, as the operation always has.
func ReadableFlag(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if asked := q.Get(name); q.Has(name) && asked != "true" && asked != "false" {
			q.Del(name)
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
		}
		next.ServeHTTP(w, r)
	})
}

// Mismatch is the error of a change made from a copy that is no longer
// current, which is answered with the record as it is now.
func Mismatch(ctx context.Context) api.Error {
	var out api.Error
	out.Error.Code, out.Error.Message = versions.ErrMismatch.APICode(), versions.ErrMismatch.Message
	if id := middleware.GetReqID(ctx); id != "" {
		out.Error.RequestId = &id
	}
	return out
}

// WithoutEmpty passes over a parameter that was sent with nothing in it, as a form sends the
// choice that no one made, instead of refusing it for not being an ID.
func WithoutEmpty(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Has(name) && q.Get(name) == "" {
			q.Del(name)
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
		}
		next.ServeHTTP(w, r)
	})
}
