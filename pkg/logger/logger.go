// Package logger builds a program's logger on the standard library's
// log/slog: JSON in production, plain text on a developer's terminal. What
// every line of a request should say travels in its context (With), and the
// values of secrets are hidden in one place.
package logger

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Options say how a program logs.
type Options struct {
	Level  slog.Level
	Text   bool // for a terminal; otherwise JSON
	Output io.Writer
	// TraceID names the trace a context is in, for each line logged with
	// it; empty when it is in none. Nil leaves traces out.
	TraceID func(context.Context) string
}

// New returns a logger. Each line logged with a context carries what With
// added to that context, and its trace.
func New(o Options) *slog.Logger {
	opts := &slog.HandlerOptions{Level: o.Level, ReplaceAttr: replace}
	var h slog.Handler = slog.NewJSONHandler(o.Output, opts)
	if o.Text {
		h = slog.NewTextHandler(o.Output, opts)
	}
	return slog.New(contextHandler{Handler: h, traceID: o.TraceID})
}

// Discard returns a logger that writes nothing.
func Discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

// off is above every level a line is logged at.
const off = slog.LevelError + 4

// Level is the level a setting names: "debug", "info", "warn", "error", or
// "disabled" for no lines at all. Any other name is "info".
func Level(name string) slog.Level {
	switch strings.ToLower(name) {
	case "trace", "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	case "fatal", "panic", "disabled":
		return off
	default:
		return slog.LevelInfo
	}
}

type attrsKey struct{}

// With returns ctx with attributes for every line logged with it, such as a
// request's ID.
func With(ctx context.Context, attrs ...slog.Attr) context.Context {
	had, _ := ctx.Value(attrsKey{}).([]slog.Attr)
	return context.WithValue(ctx, attrsKey{}, append(slices.Clip(had), attrs...))
}

// Err is an error as an attribute; nil leaves it out.
func Err(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	return slog.String("error", err.Error())
}

// contextHandler adds to each line what its context carries.
type contextHandler struct {
	slog.Handler
	traceID func(context.Context) string
}

// Handle writes a line with its context's attributes.
func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if attrs, ok := ctx.Value(attrsKey{}).([]slog.Attr); ok {
		r.AddAttrs(attrs...)
	}
	if h.traceID != nil {
		if id := h.traceID(ctx); id != "" {
			r.AddAttrs(slog.String("trace_id", id))
		}
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs keeps the context's attributes in a logger made with With.
func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{Handler: h.Handler.WithAttrs(attrs), traceID: h.traceID}
}

// WithGroup keeps the context's attributes in a logger made with WithGroup.
func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{Handler: h.Handler.WithGroup(name), traceID: h.traceID}
}

// hidden are the names whose values never reach a log.
var hidden = []string{"password", "pin", "code", "token", "secret", "authorization"}

// replace names the fields as whoever reads the logs knows them ("message",
// and levels in small letters), writes a duration in milliseconds, and hides
// secrets.
func replace(groups []string, a slog.Attr) slog.Attr {
	switch {
	case len(groups) == 0 && a.Key == slog.MessageKey:
		a.Key = "message"
	case len(groups) == 0 && a.Key == slog.LevelKey:
		a.Value = slog.StringValue(strings.ToLower(a.Value.String()))
	case slices.Contains(hidden, a.Key):
		a.Value = slog.StringValue("[hidden]")
	case a.Value.Kind() == slog.KindDuration:
		a.Value = slog.Float64Value(float64(a.Value.Duration()) / float64(time.Millisecond))
	}
	return a
}
