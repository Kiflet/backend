package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/retry"
	"github.com/kiflet/backend/pkg/tracing"
)

// gathering is how long a batch waits for more messages after its first.
const gathering = 50 * time.Millisecond

// errDeliveries is a consumer that RabbitMQ sends nothing more.
var errDeliveries = errors.New("deliveries closed")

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
	each, ok := errors.AsType[Errors](err)
	if !ok {
		return err
	}
	if i < len(each) {
		return each[i]
	}
	// Never acknowledged unless the handler said it was done.
	return errors.New("the handler said nothing of this message")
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

// consume runs handler on a queue for as long as its connection lasts.
func (b *Broker) consume(ctx context.Context, q Queue, prefetch int, handler Handler) error {
	conn, ch, err := b.open("kiflet " + q.Name)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := ch.Qos(prefetch, 0, false); err != nil {
		return err
	}
	deliveries, err := ch.ConsumeWithContext(ctx, q.Name, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	c := consumer{queue: q, ch: ch, handler: handler, log: b.log.With(slog.String("queue", q.Name))}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case why := <-closed:
			return lost(why)
		case first, ok := <-deliveries:
			if !ok {
				return errDeliveries
			}
			if err := c.handle(ctx, gather(first, deliveries, prefetch)); err != nil {
				return err
			}
		}
	}
}

// gather is a batch: a message and what else has arrived, up to most, without
// waiting long.
func gather(first amqp.Delivery, more <-chan amqp.Delivery, most int) []amqp.Delivery {
	batch := []amqp.Delivery{first}
	wait := time.NewTimer(gathering)
	defer wait.Stop()
	for len(batch) < most {
		select {
		case d, ok := <-more:
			if !ok {
				return batch
			}
			batch = append(batch, d)
		case <-wait.C:
			return batch
		}
	}
	return batch
}

// consumer handles one queue's messages over one connection.
type consumer struct {
	queue   Queue
	ch      *amqp.Channel
	handler Handler
	log     *slog.Logger
}

// handle has a batch handled, and tells RabbitMQ how each message went. Its
// error is the connection's: what it hadn't told comes again on the next.
func (c consumer) handle(ctx context.Context, batch []amqp.Delivery) error {
	from, items, err := c.read(ctx, batch)
	if err != nil || len(items) == 0 {
		return err
	}
	carriers := make([]string, len(items))
	for i, d := range items {
		carriers[i] = d.Envelope.TraceID
	}
	within, span := tracing.Consume(ctx, c.queue.Name, carriers)
	failed := c.handler(within, items)
	tracing.End(span, failed)
	if failed != nil {
		if ctx.Err() != nil {
			// Stopping: left unacknowledged, the messages go back to the queue
			// as the connection closes, for another consumer at once. What the
			// handler finished is done, and handlers ignore repeats.
			return ctx.Err()
		}
		c.log.WarnContext(ctx, "rabbitmq: handler failed", logger.Err(failed), slog.Int("messages", len(items)))
	}
	for i, d := range from {
		if err := c.settle(ctx, d, items[i].Attempt, of(failed, i)); err != nil {
			return err
		}
	}
	return nil
}

// read is the messages of a batch, each with what it came from. One that isn't an
// envelope is never going to work, and is parked at once.
func (c consumer) read(ctx context.Context, batch []amqp.Delivery) (from []amqp.Delivery, items []Delivery, err error) {
	for _, d := range batch {
		var env Envelope
		if json.Unmarshal(d.Body, &env) != nil || env.ID == "" {
			if err := c.park(ctx, d, "not an envelope"); err != nil {
				return nil, nil, err
			}
			continue
		}
		from, items = append(from, d), append(items, Delivery{Envelope: env, Attempt: attempts(d) + 1})
	}
	return from, items, nil
}

// settle tells RabbitMQ how a message went.
func (c consumer) settle(ctx context.Context, d amqp.Delivery, attempt int, failed error) error {
	switch {
	case failed == nil:
		return c.done(d.Ack(false), "ok")
	case attempt >= c.queue.MaxAttempts:
		return c.park(ctx, d, failed.Error())
	default:
		// To the retry queue, which hands it back after the delay.
		return c.done(d.Nack(false, false), "retry")
	}
}

// done counts a message that RabbitMQ was told of; err is whether it was.
func (c consumer) done(err error, result string) error {
	if err != nil {
		return fmt.Errorf("acknowledge: %w", err)
	}
	metrics.BrokerConsumed.WithLabelValues(c.queue.Name, result).Inc()
	return nil
}

// park moves a message to its queue's dead-letter queue and acknowledges
// it, so it waits there for a person instead of going round for ever.
func (c consumer) park(ctx context.Context, d amqp.Delivery, why string) error {
	headers := amqp.Table{"x-kiflet-error": why}
	for k, v := range d.Headers {
		headers[k] = v
	}
	if err := c.ch.PublishWithContext(ctx, "", c.queue.dead(), false, false, again(d, headers)); err != nil {
		return fmt.Errorf("park a message: %w", err)
	}
	if err := c.done(d.Ack(false), "parked"); err != nil {
		return err
	}
	c.log.ErrorContext(ctx, "rabbitmq: message parked after its last attempt",
		slog.String("id", d.MessageId), slog.String("error", why))
	return nil
}

// again is a message as it is published anew.
func again(d amqp.Delivery, headers amqp.Table) amqp.Publishing {
	return amqp.Publishing{
		ContentType: d.ContentType, DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Type: d.Type,
		Timestamp: d.Timestamp, Headers: headers, Body: d.Body,
	}
}

// attempts is how many times a message has failed: how often it has come
// back from its retry queue.
func attempts(d amqp.Delivery) int {
	deaths, _ := d.Headers["x-death"].([]any)
	n := 0
	for _, x := range deaths {
		death, _ := x.(amqp.Table)
		if death["reason"] != "rejected" {
			continue
		}
		switch count := death["count"].(type) {
		case int64:
			n += int(count)
		case int32:
			n += int(count)
		case string:
			if said, err := strconv.Atoi(count); err == nil {
				n += said
			}
		}
	}
	return n
}
