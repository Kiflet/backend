package tracing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// watched has every span kept, for a test to read as they end.
func watched(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	stop := use(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() {
		_ = stop(context.Background())
		otel.SetTracerProvider(noop.NewTracerProvider())
	})
	return spans
}

// said is all a span tells, in one string.
func said(s sdktrace.ReadOnlySpan) string {
	out := []string{s.Name(), s.Status().Description}
	for _, a := range s.Attributes() {
		out = append(out, string(a.Key)+"="+a.Value.String())
	}
	for _, e := range s.Events() {
		out = append(out, e.Name, fmt.Sprint(e.Attributes))
	}
	return strings.Join(out, " ")
}

func TestNothingIsTracedWithoutACollector(t *testing.T) {
	stop, err := Setup(context.Background(), "", "kiflet", "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, span := Start(context.Background(), "work")
	if span.IsRecording() || ID(ctx) != "" || Carrier(ctx) != "" {
		t.Errorf("a span is recorded: trace %q, carrier %q", ID(ctx), Carrier(ctx))
	}
	End(span, errors.New("failed"))
	if err := stop(ctx); err != nil {
		t.Error(err)
	}
}

func TestARequestGoesOnWithItsCallersTrace(t *testing.T) {
	spans := watched(t)
	const caller = "4bf92f3577b34da6a3ce929d0e0e4736"
	r := httptest.NewRequest(http.MethodGet, "/api/v1/shipments/3f2c8f1e?phone=0911223344", nil)
	r.Header.Set("traceparent", "00-"+caller+"-00f067aa0ba902b7-01")
	r, span := Request(r)
	if got := ID(r.Context()); got != caller {
		t.Errorf("trace %q, want the caller's", got)
	}
	Answered(span, r.Method, "/api/v1/shipments/{id}", http.StatusBadGateway)

	s := spans.Ended()[0]
	if s.Name() != "GET /api/v1/shipments/{id}" || s.Status().Code != codes.Error {
		t.Errorf("%q with status %v, want the route's pattern, failed", s.Name(), s.Status().Code)
	}
	if all := said(s); strings.Contains(all, "3f2c8f1e") || strings.Contains(all, "0911223344") {
		t.Errorf("the span says whose request it was: %s", all)
	}
}

func TestAnErrorsWordsStayOut(t *testing.T) {
	spans := watched(t)
	_, span := Start(context.Background(), "send a text")
	End(span, fmt.Errorf("the gateway refused 0911223344: %w", context.DeadlineExceeded))
	s := spans.Ended()[0]
	if s.Status().Code != codes.Error || !strings.Contains(said(s), "error.type=timeout") {
		t.Errorf("%s, want it failed by a timeout", said(s))
	}
	if strings.Contains(said(s), "0911223344") {
		t.Errorf("the span has the error's words: %s", said(s))
	}
}

func TestABatchFollowsItsMessages(t *testing.T) {
	spans := watched(t)
	sent := func() (carrier, id string) {
		ctx, span := Start(context.Background(), "request")
		defer span.End()
		return Carrier(ctx), ID(ctx)
	}
	one, first := sent()
	two, second := sent()

	// Of one trace, and with a message that is in none: it goes on.
	ctx, span := Consume(context.Background(), "notify.sms", []string{one, "", one})
	span.End()
	if ID(ctx) != first {
		t.Errorf("a batch from one trace is in %q, want %q", ID(ctx), first)
	}
	// Of two: a trace of its own, which names both.
	ctx, span = Consume(context.Background(), "tracking.ingest", []string{one, two, "not a trace"})
	span.End()
	if id := ID(ctx); id == first || id == second || id == "" {
		t.Errorf("a batch from two traces is in %q, want one of its own", id)
	}
	ended := spans.Ended()
	if links := ended[len(ended)-1].Links(); len(links) != 2 {
		t.Errorf("it names %d traces, want 2", len(links))
	}
	var many []string
	for range 3 * mostLinks {
		c, _ := sent()
		many = append(many, c)
	}
	_, span = Consume(context.Background(), "tracking.ingest", many)
	span.End()
	ended = spans.Ended()
	if links := ended[len(ended)-1].Links(); len(links) != mostLinks {
		t.Errorf("a large batch names %d traces, want %d", len(links), mostLinks)
	}
}

func TestACallTellsNothingOfTheTrace(t *testing.T) {
	spans := watched(t)
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, parent := Start(context.Background(), "request")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/hook/secret-token", nil)
	res, err := (&http.Client{Transport: Transport("webhook", nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	parent.End()
	if got.Get("Traceparent") != "" {
		t.Errorf("whoever is called hears of the trace: %q", got.Get("Traceparent"))
	}
	s := spans.Ended()[0]
	if s.Name() != "call webhook" || s.Status().Code != codes.Error || s.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("%s, want a failed call within the request", said(s))
	}
	if strings.Contains(said(s), "secret-token") || strings.Contains(said(s), "127.0.0.1") {
		t.Errorf("the span has the address: %s", said(s))
	}
}

func TestAQuerysSpan(t *testing.T) {
	spans := watched(t)
	query := func(ctx context.Context, sql string, err error) {
		ctx = Postgres{}.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql, Args: []any{"0911223344"}})
		Postgres{}.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: err})
	}
	// A loop looking for work isn't in a trace, and begins none.
	query(context.Background(), "-- name: ClaimMessages :many\nSELECT 1", nil)
	if n := len(spans.Ended()); n != 0 {
		t.Fatalf("%d spans outside a trace, want none", n)
	}

	ctx, parent := Start(context.Background(), "request")
	query(ctx, "-- name: GetTenant :one\nSELECT * FROM tenants WHERE id = $1", nil)
	query(ctx, "INSERT INTO x VALUES ('0911223344')", &pgconn.PgError{Code: "23505", Message: "0911223344 is there"})
	query(ctx, "SELECT\n1", &pgconn.PgError{Code: "57014", Message: "canceling statement"})
	if !parent.IsRecording() {
		t.Error("a query ended the span it was made in")
	}
	parent.End()
	for i, want := range []struct {
		name string
		code codes.Code
	}{{"query GetTenant", codes.Unset}, {"query INSERT", codes.Unset}, {"query SELECT", codes.Error}} {
		s := spans.Ended()[i]
		if s.Name() != want.name || s.Status().Code != want.code {
			t.Errorf("%q with status %v, want %q with %v", s.Name(), s.Status().Code, want.name, want.code)
		}
		if strings.Contains(said(s), "0911223344") {
			t.Errorf("the span has what was asked for: %s", said(s))
		}
	}
}

// A company's query goes as a batch, behind what confines it to the company.
func TestABatchOfQueriesSpan(t *testing.T) {
	spans := watched(t)
	ctx, parent := Start(context.Background(), "request")
	send := func(errs ...error) {
		b := &pgx.Batch{}
		b.Queue("SELECT set_config('role', $1, true)", "0911223344")
		b.Queue("-- name: ListShipments :many\nSELECT 1", "0911223344")
		ctx := Postgres{}.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: b})
		for _, err := range errs {
			Postgres{}.TraceBatchQuery(ctx, nil, pgx.TraceBatchQueryData{Err: err})
		}
		Postgres{}.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{})
	}
	send(nil, nil)
	send(nil, &pgconn.PgError{Code: "42501", Message: "0911223344 isn't yours"})
	// An empty one is in no span, and ends none.
	empty := Postgres{}.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: &pgx.Batch{}})
	Postgres{}.TraceBatchEnd(empty, nil, pgx.TraceBatchEndData{})
	if n := len(spans.Ended()); n != 2 {
		t.Fatalf("%d spans, want 2", n)
	}
	parent.End()
	for i, want := range []codes.Code{codes.Unset, codes.Error} {
		s := spans.Ended()[i]
		if s.Name() != "query ListShipments" || s.Status().Code != want || strings.Contains(said(s), "0911223344") {
			t.Errorf("%s with status %v, want query ListShipments with %v", said(s), s.Status().Code, want)
		}
	}
}

func TestQueryNames(t *testing.T) {
	for sql, want := range map[string]string{
		"-- name: ListShipments :many\n-- tenant: none, x\nSELECT": "ListShipments",
		"\n\t\tSELECT id FROM x":                                   "SELECT",
		"commit":                                                   "COMMIT",
		"BEGIN; SET LOCAL ROLE x":                                  "BEGIN",
		"(SELECT 1)":                                               "other",
		"":                                                         "other",
		"'0911223344'":                                             "other",
	} {
		if got := queryName(sql); got != want {
			t.Errorf("queryName(%q) = %q, want %q", sql, got, want)
		}
	}
}
