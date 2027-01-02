// Package tracing follows a piece of work through Kiflet (docs/architecture.md,
// section 14): a request, the queries it makes, the messages it sends and what
// the workers do with them, each a span with how long it took, sent to an
// OpenTelemetry collector.
//
// A span says what kind of work it was, never whose: a route's pattern, a
// query's name, a queue. No company, user or shipment, no address asked for,
// no argument and no error's words, which may hold any of them. The log has
// those, under the same trace_id.
//
// Until Setup is called with a collector's address every span is nothing, and
// costs nothing.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	name = "github.com/kiflet/backend"
	// sendTimeout is how long the collector has to take a batch.
	sendTimeout = 5 * time.Second
	// quietFor is how long nothing more is said of one that is away.
	quietFor = time.Minute
)

func tracer() trace.Tracer { return otel.Tracer(name) }

// Setup sends this process's spans to the collector at endpoint
// (http://collector:4318), under the name service, until the function it
// returns is called, which sends what is left. With no endpoint it does
// nothing. A collector that is away costs spans and nothing else: lost hears
// of it, at most once a minute.
//
// OTEL_TRACES_SAMPLER and OTEL_TRACES_SAMPLER_ARG say how many traces are
// begun: all of them, unless they are set.
func Setup(
	ctx context.Context, endpoint, service, roles string, lost func(error),
) (flush func(context.Context) error, err error) {
	if endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint+"/v1/traces"), otlptracehttp.WithTimeout(sendTimeout))
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	var said atomic.Bool
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		if said.CompareAndSwap(false, true) {
			time.AfterFunc(quietFor, func() { said.Store(false) })
			lost(err)
		}
	}))
	return use(sdktrace.WithBatcher(exporter), sdktrace.WithResource(resource.NewSchemaless(
		attribute.String("service.name", service), attribute.String("kiflet.roles", roles),
	))), nil
}

// use makes a provider with opts everyone's.
func use(opts ...sdktrace.TracerProviderOption) func(context.Context) error {
	p := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(p)
	return p.Shutdown
}

// Start begins a span, within ctx's if it has one. What is called what is a
// short, fixed list: never put an ID in it.
func Start(ctx context.Context, what string) (context.Context, trace.Span) {
	return tracer().Start(ctx, what)
}

// End ends a span, as failed when err isn't nil. The error's words stay out of
// it: only its kind is told.
func End(span trace.Span, err error) {
	if err != nil {
		fail(span, kind(err))
	}
	span.End()
}

// fail marks a span as failed, with an error of a kind.
func fail(span trace.Span, kind string) {
	span.SetAttributes(attribute.String("error.type", kind))
	span.SetStatus(codes.Error, "")
}

// kind is what sort of error err is, without its words.
func kind(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return fmt.Sprintf("%T", err)
}

// ID is the trace ctx is in, for the log: empty when it is in none.
func ID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsSampled() {
		return sc.TraceID().String()
	}
	return ""
}

// The W3C's way of naming a trace and the span within it, in a header or a
// message: "00-<trace>-<span>-<flags>".
var format propagation.TraceContext

const header = "traceparent"

// Carrier is where ctx is, for a message to take along (Consume): empty when
// it is in no trace.
func Carrier(ctx context.Context) string {
	m := propagation.MapCarrier{}
	format.Inject(ctx, m)
	return m[header]
}

// from is ctx where a carrier says it was sent from.
func from(ctx context.Context, carrier string) context.Context {
	return format.Extract(ctx, propagation.MapCarrier{header: carrier})
}

// Request begins the span of a request to this server, within the caller's
// trace when it names one: Kiflet/web's server does, and Caddy lets no one
// else.
func Request(r *http.Request) (*http.Request, trace.Span) {
	ctx, span := tracer().Start(from(r.Context(), r.Header.Get(header)), r.Method,
		trace.WithSpanKind(trace.SpanKindServer))
	return r.WithContext(ctx), span
}

// Answered ends a request's span, under its route's pattern
// (/app/shipments/{id}).
func Answered(span trace.Span, method, route string, status int) {
	span.SetName(method + " " + route)
	span.SetAttributes(attribute.String("http.request.method", method), attribute.String("http.route", route),
		attribute.Int("http.response.status_code", status))
	if status >= http.StatusInternalServerError {
		fail(span, fmt.Sprint(status))
	}
	span.End()
}

// mostLinks is how many messages' traces one batch names.
const mostLinks = 32

// Consume begins the span of handling a batch from a queue, whose messages
// carried carriers (Carrier). A batch from one trace goes on with it. One from
// several is a trace of its own that names them.
func Consume(ctx context.Context, queue string, carriers []string) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(
		attribute.String("messaging.system", "rabbitmq"), attribute.String("messaging.destination.name", queue),
		attribute.Int("messaging.batch.message_count", len(carriers)),
	)}
	var links []trace.Link
	seen := map[string]bool{}
	nowhere := trace.ContextWithSpanContext(ctx, trace.SpanContext{})
	for _, c := range carriers {
		if c == "" || seen[c] || len(links) == mostLinks {
			continue
		}
		seen[c] = true
		if sent := trace.SpanContextFromContext(from(nowhere, c)); sent.IsValid() {
			links = append(links, trace.Link{SpanContext: sent})
		}
	}
	if len(links) == 1 {
		ctx = trace.ContextWithRemoteSpanContext(ctx, links[0].SpanContext)
	} else {
		opts = append(opts, trace.WithNewRoot(), trace.WithLinks(links...))
	}
	return tracer().Start(ctx, "handle "+queue, opts...)
}

// Transport makes a span of each request sent through next (nil: Go's own), as
// a call to whom: a provider's name, never an address. Whoever is called isn't
// told of the trace.
func Transport(whom string, next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return transport{whom, next}
}

type transport struct {
	whom string
	next http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, span := tracer().Start(r.Context(), "call "+t.whom, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.request.method", r.Method), attribute.String("peer.service", t.whom)))
	res, err := t.next.RoundTrip(r.WithContext(ctx))
	if err == nil {
		span.SetAttributes(attribute.Int("http.response.status_code", res.StatusCode))
		if res.StatusCode >= http.StatusInternalServerError {
			fail(span, fmt.Sprint(res.StatusCode))
		}
	}
	End(span, err)
	return res, err
}
