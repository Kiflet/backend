// Package broker is Kiflet's connection to RabbitMQ (docs/architecture.md,
// section 6): the exchanges and queues, publishing with confirms, and
// consumers that acknowledge a message only once it has been handled.
//
// Every message is an Envelope. Delivery is at least once: a consumer may
// see a message twice, and each handler is idempotent (a unique key, or
// processed_messages). A handler that fails has its message tried again
// after its queue's delay, through a retry queue; after MaxAttempts it is
// parked in the queue's dead-letter queue for a person to look at.
package broker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/trace"

	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/retry"
	"github.com/kiflet/backend/pkg/tracing"
)

// The exchanges.
const (
	// Events: what happened (shipment.status_changed), to whoever listens.
	Events = "kiflet.events"
	// Commands: work for one kind of worker (tracking.positions).
	Commands = "kiflet.commands"
	// Jobs: the scheduler's timed work.
	Jobs = "kiflet.jobs"
	// Live: updates for open dashboards, best-effort.
	Live = "kiflet.live"
)

// Envelope is every message's shape. Consumers ignore versions they don't
// know.
type Envelope struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Version    int       `json:"version"`
	TenantID   string    `json:"tenant_id,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
	// TraceID is where its sender was in which trace (tracing.Carrier).
	TraceID string          `json:"trace_id,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

// NewEnvelope wraps a payload with a new ID.
func NewEnvelope(typ, tenantID string, payload any) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{ID: NewID(), Type: typ, Version: 1, TenantID: tenantID, OccurredAt: time.Now().UTC(), Payload: raw}, nil
}

// NewID is a random UUID (version 4).
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Message is one envelope on its way to an exchange.
type Message struct {
	Exchange   string
	RoutingKey string
	Envelope   Envelope
	// Expires, when set, drops the message if no consumer has taken it in
	// that time.
	Expires time.Duration
}

// Queue is a durable queue with its bindings and its retry policy.
type Queue struct {
	Name     string
	Bindings []Binding
	// RetryAfter is how long a failed message waits before it is tried
	// again; MaxAttempts how many tries it gets before it is parked.
	RetryAfter  time.Duration
	MaxAttempts int
}

// Binding routes an exchange's messages to a queue.
type Binding struct{ Exchange, Key string }

// Topology is the queues of docs/architecture.md section 6 that exist so
// far. A queue is declared by every process, consumer or not, so that a
// message published before its consumer first starts is kept.
var Topology = []Queue{
	{
		Name: "tracking.ingest", Bindings: []Binding{{Commands, "tracking.positions"}},
		// Five minutes in all: the database may be away longer than a
		// moment, and what is parked waits for a person.
		RetryAfter: 10 * time.Second, MaxAttempts: 30,
	},
	// The senders. A message names rows in Postgres, which keep their own
	// retry schedule: these retries are for the database being away.
	{
		// Codes and passwords, which someone is waiting for.
		Name: "notify.code", Bindings: []Binding{{Commands, "notify.code"}},
		RetryAfter: 10 * time.Second, MaxAttempts: 5,
	},
	{
		Name: "notify.sms", Bindings: []Binding{{Commands, "notify.sms"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	{
		Name: "notify.email", Bindings: []Binding{{Commands, "notify.email"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	{
		// The events drivers are notified of (internal/modules/notify): the
		// first consumer of kiflet.events. It gives up by itself, so none
		// is parked: a push that is late is no longer news.
		Name: "notify.push", Bindings: []Binding{{Events, "shipment.*"}, {Events, "broadcast.sent"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 4,
	},
	{
		Name: "webhook.deliver", Bindings: []Binding{{Commands, "webhook.deliver"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	// The timed jobs, named by the scheduler as they fall due. A job that
	// fails is recorded and runs at its next turn, so there is no retry.
	{
		Name: "jobs.scheduled", Bindings: []Binding{{Jobs, "jobs.scheduled"}},
		RetryAfter: time.Minute, MaxAttempts: 1,
	},
}

// Broker is a connection to RabbitMQ that comes back by itself when it is
// lost.
type Broker struct {
	urls []string // the nodes of one cluster
	log  *slog.Logger

	mu     sync.Mutex
	conn   *amqp.Connection
	pub    *amqp.Channel // in confirm mode
	closed bool
	// again is the reconnection under way, if one is.
	again *reconnection
}

// reconnection is one try to connect again.
type reconnection struct {
	since time.Time
	done  chan struct{} // closed when it has ended
	err   error         // set by then
}

// patience is how long a caller waits for a reconnection. Whoever publishes
// has another way or tries again later, and may have a person waiting: the
// reconnection goes on without them.
const patience = 500 * time.Millisecond

// Dial connects and declares the exchanges and queues. The address may be
// several, with commas between them: the nodes of a cluster, any of which
// will do.
func Dial(ctx context.Context, url string, log *slog.Logger) (*Broker, error) {
	b := &Broker{urls: addresses(url), log: log}
	if len(b.urls) == 0 {
		return nil, errors.New("rabbitmq: no address")
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := b.connect()
		if err == nil {
			return b, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("rabbitmq: %w", err)
		}
		log.WarnContext(ctx, "rabbitmq not ready, retrying", logger.Err(err))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// addresses splits RABBITMQ_URL.
func addresses(list string) []string {
	var urls []string
	for u := range strings.SplitSeq(list, ",") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	return urls
}

// nodeTimeout is how long a node has to answer before the next is tried, or
// the same again: a machine that is gone says nothing at all.
const nodeTimeout = 3 * time.Second

// open connects to a node, whichever answers first in an order of chance
// (so the connections spread over them), and declares the exchanges and
// queues there: a node cut off from the others takes a connection, but
// can't do that.
func (b *Broker) open(name string) (*amqp.Connection, *amqp.Channel, error) {
	cfg := amqp.Config{
		Heartbeat: 10 * time.Second, Properties: amqp.Table{"connection_name": name},
		Dial: amqp.DefaultDial(nodeTimeout),
	}
	var errs []error
	for _, i := range mathrand.Perm(len(b.urls)) { //nolint:gosec // G404: only spreads the connections
		conn, err := amqp.DialConfig(b.urls[i], cfg)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ch, err := conn.Channel()
		if err == nil {
			err = declare(ch)
		}
		if err == nil {
			return conn, ch, nil
		}
		_ = conn.Close()
		errs = append(errs, err)
	}
	return nil, nil, errors.Join(errs...)
}

func (b *Broker) connect() error {
	conn, ch, err := b.open("kiflet")
	if err != nil {
		return err
	}
	if err := ch.Confirm(false); err != nil {
		_ = conn.Close()
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		_ = conn.Close()
		return errClosed
	}
	b.conn, b.pub = conn, ch
	return nil
}

var errClosed = errors.New("rabbitmq: closed")

// declare makes the exchanges and queues; declaring what exists with the
// same settings changes nothing.
func declare(ch *amqp.Channel) error {
	for name, kind := range map[string]string{Events: "topic", Commands: "direct", Jobs: "direct", Live: "topic"} {
		if err := ch.ExchangeDeclare(name, kind, true, false, false, false, nil); err != nil {
			return fmt.Errorf("exchange %s: %w", name, err)
		}
	}
	for _, q := range Topology {
		// Failed messages go to the retry queue, which hands them back
		// after the delay.
		if _, err := ch.QueueDeclare(q.Name, true, false, false, false, amqp.Table{
			"x-queue-type":              "quorum",
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": q.Name + ".retry",
		}); err != nil {
			return fmt.Errorf("queue %s: %w", q.Name, err)
		}
		if _, err := ch.QueueDeclare(q.Name+".retry", true, false, false, false, amqp.Table{
			"x-queue-type":              "quorum",
			"x-message-ttl":             q.RetryAfter.Milliseconds(),
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": q.Name,
		}); err != nil {
			return fmt.Errorf("queue %s.retry: %w", q.Name, err)
		}
		if _, err := ch.QueueDeclare(q.Name+".dead", true, false, false, false, amqp.Table{"x-queue-type": "quorum"}); err != nil {
			return fmt.Errorf("queue %s.dead: %w", q.Name, err)
		}
		for _, bd := range q.Bindings {
			if err := ch.QueueBind(q.Name, bd.Key, bd.Exchange, false, nil); err != nil {
				return fmt.Errorf("bind %s: %w", q.Name, err)
			}
		}
	}
	return nil
}

// channel is the publishing channel. When it was lost, the first caller has
// it made again in the background, and callers wait for that for as long as
// their patience lasts from when it began: with RabbitMQ gone, they are told
// so at once.
func (b *Broker) channel() (*amqp.Channel, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, errClosed
	}
	if b.pub != nil && !b.pub.IsClosed() {
		defer b.mu.Unlock()
		return b.pub, nil
	}
	r := b.again
	if r == nil {
		r = &reconnection{since: time.Now(), done: make(chan struct{})}
		b.again = r
		go func() {
			r.err = b.connect()
			b.mu.Lock()
			b.again = nil
			b.mu.Unlock()
			close(r.done)
		}()
	}
	b.mu.Unlock()

	wait := time.NewTimer(patience - time.Since(r.since))
	defer wait.Stop()
	select {
	case <-r.done:
	case <-wait.C:
		return nil, errors.New("rabbitmq: the connection is lost, and being made again")
	}
	if r.err != nil {
		return nil, fmt.Errorf("rabbitmq: %w", r.err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pub, nil
}

// Publish sends messages and returns once RabbitMQ has confirmed it holds
// every one, or with an error: then any of them may or may not be held, and
// the caller sends them again (consumers are idempotent).
func (b *Broker) Publish(ctx context.Context, msgs ...Message) (err error) {
	if len(msgs) == 0 {
		return nil
	}
	if tracing.ID(ctx) != "" {
		var span trace.Span
		ctx, span = tracing.Start(ctx, "publish "+msgs[0].RoutingKey)
		defer func() { tracing.End(span, err) }()
	}
	here := tracing.Carrier(ctx)
	ch, err := b.channel()
	if err != nil {
		return err
	}
	// The channel numbers each message for its confirm, so several callers
	// may publish on it at once; each waits for its own messages' confirms.
	confirms := make([]*amqp.DeferredConfirmation, 0, len(msgs))
	for _, m := range msgs {
		// An event from the outbox has where it was written.
		if m.Envelope.TraceID == "" {
			m.Envelope.TraceID = here
		}
		body, err := json.Marshal(m.Envelope)
		if err != nil {
			return err
		}
		dc, err := ch.PublishWithDeferredConfirmWithContext(ctx, m.Exchange, m.RoutingKey, false, false, amqp.Publishing{
			ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: m.Envelope.ID,
			Type: m.Envelope.Type, Timestamp: m.Envelope.OccurredAt, Body: body, Expiration: expiration(m.Expires),
		})
		if err != nil {
			return fmt.Errorf("rabbitmq: publish: %w", err)
		}
		confirms = append(confirms, dc)
	}
	for _, dc := range confirms {
		ok, err := dc.WaitContext(ctx)
		if err != nil {
			return fmt.Errorf("rabbitmq: confirm: %w", err)
		}
		if !ok {
			return errors.New("rabbitmq: a message was refused")
		}
	}
	for _, m := range msgs {
		metrics.BrokerPublished.WithLabelValues(m.Exchange).Inc()
	}
	return nil
}

// Delivery is a message handed to a consumer.
type Delivery struct {
	Envelope Envelope
	// Attempt is 1 the first time, 2 after one failure, and so on.
	Attempt int
}

// Handler handles a batch of messages. Returning nil acknowledges them
// all; an error sends them all to be tried again, and Errors only those
// that have one.
type Handler func(ctx context.Context, batch []Delivery) error

// Errors says how each message of a batch went, in the batch's order: nil
// for one that is done.
type Errors []error

// Err is e as a Handler returns it: nil when every message is done.
func (e Errors) Err() error {
	if errors.Join(e...) == nil {
		return nil
	}
	return e
}

func (e Errors) Error() string {
	var first error
	n := 0
	for _, err := range e {
		if err == nil {
			continue
		}
		if n++; first == nil {
			first = err
		}
	}
	return fmt.Sprintf("%d of %d messages failed, the first with: %v", n, len(e), first)
}

func (e Errors) Unwrap() []error { return e }

// of is what err, a Handler's, says of message i.
func of(err error, i int) error {
	if each, ok := err.(Errors); ok { // returned as it is, never wrapped
		if i < len(each) {
			return each[i]
		}
		// Never acknowledged unless the handler said it was done.
		return errors.New("the handler said nothing of this message")
	}
	return err
}

// Consume runs handler on queue until ctx ends, in batches of up to
// prefetch messages (a batch is what arrives within a short wait),
// reconnecting when the connection is lost.
func (b *Broker) Consume(ctx context.Context, queue string, prefetch int, handler Handler) {
	q, ok := lookup(queue)
	if !ok {
		b.log.ErrorContext(ctx, "rabbitmq: no such queue in the topology", slog.String("queue", queue))
		return
	}
	retry.Keep(ctx, func(ctx context.Context) error { return b.consume(ctx, q, prefetch, handler) },
		func(err error, wait time.Duration) {
			b.log.WarnContext(ctx, "rabbitmq: consumer lost",
				logger.Err(err), slog.String("queue", queue), slog.Duration("retry_in", wait))
		})
}

func lookup(name string) (Queue, bool) {
	for _, q := range Topology {
		if q.Name == name {
			return q, true
		}
	}
	return Queue{}, false
}

func (b *Broker) consume(ctx context.Context, q Queue, prefetch int, handler Handler) error {
	conn, ch, err := b.open("kiflet " + q.Name)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck // closing
	if err := ch.Qos(prefetch, 0, false); err != nil {
		return err
	}
	deliveries, err := ch.ConsumeWithContext(ctx, q.Name, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	for {
		var batch []amqp.Delivery
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-closed:
			return fmt.Errorf("connection closed: %v", e)
		case d, ok := <-deliveries:
			if !ok {
				return errors.New("deliveries closed")
			}
			batch = append(batch, d)
		}
		// What else has arrived, up to prefetch, without waiting long.
		wait := time.NewTimer(50 * time.Millisecond)
	more:
		for len(batch) < prefetch {
			select {
			case d, ok := <-deliveries:
				if !ok {
					break more
				}
				batch = append(batch, d)
			case <-wait.C:
				break more
			}
		}
		wait.Stop()
		b.handle(ctx, ch, q, batch, handler)
	}
}

func (b *Broker) handle(ctx context.Context, ch *amqp.Channel, q Queue, batch []amqp.Delivery, handler Handler) {
	items := make([]Delivery, 0, len(batch))
	var good []amqp.Delivery
	for _, d := range batch {
		var env Envelope
		if err := json.Unmarshal(d.Body, &env); err != nil || env.ID == "" {
			// Never going to work: parked at once.
			b.park(ctx, ch, q, d, "not an envelope")
			continue
		}
		items = append(items, Delivery{Envelope: env, Attempt: attempts(d) + 1})
		good = append(good, d)
	}
	if len(good) == 0 {
		return
	}
	carriers := make([]string, len(items))
	for i, d := range items {
		carriers[i] = d.Envelope.TraceID
	}
	within, span := tracing.Consume(ctx, q.Name, carriers)
	err := handler(within, items)
	tracing.End(span, err)
	if err != nil && ctx.Err() != nil {
		// Stopping: left unacknowledged, the messages go back to the queue
		// as the connection closes, for another consumer at once. What the
		// handler finished is done, and handlers ignore repeats.
		return
	}
	for i, d := range good {
		failed := of(err, i)
		switch {
		case failed == nil:
			_ = d.Ack(false)
			metrics.BrokerConsumed.WithLabelValues(q.Name, "ok").Inc()
		case items[i].Attempt >= q.MaxAttempts:
			b.park(ctx, ch, q, d, failed.Error())
		default:
			// To the retry queue, which hands it back after the delay.
			_ = d.Nack(false, false)
			metrics.BrokerConsumed.WithLabelValues(q.Name, "retry").Inc()
		}
	}
	if err != nil {
		b.log.WarnContext(ctx, "rabbitmq: handler failed",
			logger.Err(err), slog.String("queue", q.Name), slog.Int("messages", len(good)))
	}
}

// park moves a message to its queue's dead-letter queue and acknowledges
// it, so it waits there for a person instead of going round for ever.
func (b *Broker) park(ctx context.Context, ch *amqp.Channel, q Queue, d amqp.Delivery, why string) {
	headers := amqp.Table{"x-kiflet-error": why}
	for k, v := range d.Headers {
		headers[k] = v
	}
	err := ch.PublishWithContext(ctx, "", q.Name+".dead", false, false, amqp.Publishing{
		ContentType: d.ContentType, DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Type: d.Type,
		Timestamp: d.Timestamp, Headers: headers, Body: d.Body,
	})
	if err != nil {
		// Left unacknowledged: it comes back when the channel closes.
		b.log.ErrorContext(ctx, "rabbitmq: park a message", logger.Err(err), slog.String("queue", q.Name))
		return
	}
	_ = d.Ack(false)
	metrics.BrokerConsumed.WithLabelValues(q.Name, "parked").Inc()
	b.log.ErrorContext(ctx, "rabbitmq: message parked after its last attempt",
		slog.String("queue", q.Name), slog.String("id", d.MessageId), slog.String("error", why))
}

// attempts is how many times a message has failed: how often it has come
// back from its retry queue.
func attempts(d amqp.Delivery) int {
	deaths, _ := d.Headers["x-death"].([]any)
	n := 0
	for _, x := range deaths {
		t, _ := x.(amqp.Table)
		if reason, _ := t["reason"].(string); reason != "rejected" {
			continue
		}
		switch c := t["count"].(type) {
		case int64:
			n += int(c)
		case int32:
			n += int(c)
		case string:
			v, _ := strconv.Atoi(c)
			n += v
		}
	}
	return n
}

// expiration is a message's TTL as AMQP writes it, or none.
func expiration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return strconv.FormatInt(d.Milliseconds(), 10)
}

// Waiting is how many messages wait in a queue, not yet handed to a
// consumer.
func (b *Broker) Waiting(ctx context.Context, queue string) (int, error) {
	if _, err := b.channel(); err != nil {
		return 0, err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	ch, err := conn.Channel()
	if err != nil {
		return 0, err
	}
	defer ch.Close() //nolint:errcheck // closing
	q, err := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
	if err != nil {
		return 0, err
	}
	return q.Messages, ctx.Err()
}

// Parked is how many of a queue's messages are parked after their last
// attempt. They are only counted: reading one and handing it back counts
// as a delivery, and RabbitMQ drops a message delivered too often.
func (b *Broker) Parked(ctx context.Context, queue string) (int, error) {
	if _, ok := lookup(queue); !ok {
		return 0, fmt.Errorf("rabbitmq: no queue named %q", queue)
	}
	return b.Waiting(ctx, queue+".dead")
}

// RetryParked puts a queue's parked messages back on it, each with all its
// attempts again, and says how many. Each is confirmed on its queue before
// it leaves the parked ones: stopped halfway, one may be on both, and
// handlers ignore repeats. Only what is parked at the start is put back, so
// messages that fail again at once don't go round for ever.
func (b *Broker) RetryParked(ctx context.Context, queue string) (int, error) {
	waiting, err := b.Parked(ctx, queue)
	if err != nil {
		return 0, err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	ch, err := conn.Channel()
	if err != nil {
		return 0, err
	}
	defer ch.Close() //nolint:errcheck // closing
	if err := ch.Confirm(false); err != nil {
		return 0, err
	}
	for n := range waiting {
		d, ok, err := ch.Get(queue+".dead", false)
		if err != nil || !ok {
			return n, err
		}
		// Without its headers, which count its attempts.
		dc, err := ch.PublishWithDeferredConfirmWithContext(ctx, "", queue, false, false, amqp.Publishing{
			ContentType: d.ContentType, DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Type: d.Type,
			Timestamp: d.Timestamp, Body: d.Body,
		})
		if err != nil {
			return n, fmt.Errorf("rabbitmq: publish: %w", err)
		}
		if ok, err := dc.WaitContext(ctx); err != nil || !ok {
			return n, errors.Join(errors.New("rabbitmq: a message wasn't confirmed; it is still parked"), err)
		}
		if err := d.Ack(false); err != nil {
			return n, err
		}
	}
	return waiting, nil
}

// Ready says whether the publishing connection is open, for /readyz.
func (b *Broker) Ready() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil && !b.conn.IsClosed()
}

// Close closes the connection.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.conn != nil {
		_ = b.conn.Close()
	}
}
