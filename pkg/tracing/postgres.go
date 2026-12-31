package tracing

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Postgres makes a span of each query made within one, by the name sqlc knows
// it by, and of waiting for a connection when the pool had none free. A batch
// is one span, named by its last query: a company's query is sent as one,
// behind what confines it to the company (internal/platform/database). The
// loops that look for work every few seconds are in no span, and stay out.
type Postgres struct{}

var (
	_ pgx.QueryTracer       = Postgres{}
	_ pgx.BatchTracer       = Postgres{}
	_ pgxpool.AcquireTracer = Postgres{}
)

var inPostgres = attribute.String("db.system.name", "postgresql")

const (
	// waitWorthTelling is how long waiting for a connection takes before a
	// trace tells of it.
	waitWorthTelling = time.Millisecond
	// constraint is the class of errors about what is there already, or isn't.
	constraint = "23"
)

type (
	queryKey   struct{}
	acquireKey struct{}
)

// asked is a query, or a batch of them, being answered.
type asked struct {
	span trace.Span
	err  error // the first of a batch's queries to fail
}

// ask begins the span of a query.
func ask(ctx context.Context, sql string) context.Context {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx
	}
	ctx, span := tracer().Start(ctx, "query "+queryName(sql),
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(inPostgres))
	return context.WithValue(ctx, queryKey{}, &asked{span: span})
}

// answered ends it.
func answered(ctx context.Context, err error) {
	q, ok := ctx.Value(queryKey{}).(*asked)
	if !ok {
		return
	}
	if q.err != nil {
		err = q.err
	}
	if pg, is := errors.AsType[*pgconn.PgError](err); is {
		q.span.SetAttributes(attribute.String("db.response.status_code", pg.Code))
		// An answer, which the caller expects.
		if strings.HasPrefix(pg.Code, constraint) {
			err = nil
		}
	}
	End(q.span, err)
}

// TraceQueryStart begins a query's span.
func (Postgres) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	return ask(ctx, q.SQL)
}

// TraceQueryEnd ends it, once its rows have been read.
func (Postgres) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	answered(ctx, q.Err)
}

// TraceBatchStart begins a batch's span.
func (Postgres) TraceBatchStart(ctx context.Context, _ *pgx.Conn, b pgx.TraceBatchStartData) context.Context {
	if b.Batch == nil || len(b.Batch.QueuedQueries) == 0 {
		return ctx
	}
	return ask(ctx, b.Batch.QueuedQueries[len(b.Batch.QueuedQueries)-1].SQL)
}

// TraceBatchQuery notes a query of the batch that failed.
func (Postgres) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, b pgx.TraceBatchQueryData) {
	if q, ok := ctx.Value(queryKey{}).(*asked); ok && q.err == nil {
		q.err = b.Err
	}
}

// TraceBatchEnd ends it, once every answer has been read.
func (Postgres) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, b pgx.TraceBatchEndData) {
	answered(ctx, b.Err)
}

// TraceAcquireStart notes when waiting for a connection began.
func (Postgres) TraceAcquireStart(
	ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData,
) context.Context {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx
	}
	//nolint:forbidigo // a span's beginning, as the tracer's own
	return context.WithValue(ctx, acquireKey{}, time.Now())
}

// TraceAcquireEnd tells of it when it took a while.
func (Postgres) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, a pgxpool.TraceAcquireEndData) {
	since, ok := ctx.Value(acquireKey{}).(time.Time)
	if !ok || (a.Err == nil && time.Since(since) < waitWorthTelling) {
		return
	}
	_, span := tracer().Start(ctx, "wait for a connection",
		trace.WithTimestamp(since), trace.WithAttributes(inPostgres))
	End(span, a.Err)
}

// queryName is what sqlc calls a query ("-- name: GetTenant :one"), or the
// first word of one written by hand: SELECT, or COMMIT.
func queryName(sql string) string {
	sql, named := strings.CutPrefix(sql, "-- name: ")
	word := strings.TrimSpace(sql)
	if end := strings.IndexAny(word, " \t\n;("); end >= 0 {
		word = word[:end]
	}
	if named {
		return word
	}
	word = strings.ToUpper(word)
	if word == "" || len(word) > 16 || strings.Trim(word, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return "other"
	}
	return word
}
