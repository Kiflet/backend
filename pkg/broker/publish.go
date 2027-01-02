package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/trace"

	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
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

// NewEnvelope wraps the payload of what happened at a time, with a new ID.
func NewEnvelope(typ, tenantID string, at time.Time, payload any) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{
		ID: uuid.NewString(), Type: typ, Version: 1, TenantID: tenantID, OccurredAt: at.UTC(), Payload: raw,
	}, nil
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
	ch, err := b.channel()
	if err != nil {
		return err
	}
	// The channel numbers each message for its confirm, so several callers
	// may publish on it at once; each waits for its own messages' confirms.
	confirms := make([]*amqp.DeferredConfirmation, len(msgs))
	for i, m := range msgs {
		if confirms[i], err = send(ctx, ch, m); err != nil {
			return err
		}
	}
	for _, c := range confirms {
		if err := confirmed(ctx, c); err != nil {
			return err
		}
	}
	for _, m := range msgs {
		metrics.BrokerPublished.WithLabelValues(m.Exchange).Inc()
	}
	return nil
}

// send puts a message on the wire, and returns what tells when RabbitMQ holds it.
func send(ctx context.Context, ch *amqp.Channel, m Message) (*amqp.DeferredConfirmation, error) {
	// An event from the outbox has where it was written.
	if m.Envelope.TraceID == "" {
		m.Envelope.TraceID = tracing.Carrier(ctx)
	}
	body, err := json.Marshal(m.Envelope)
	if err != nil {
		return nil, err
	}
	c, err := ch.PublishWithDeferredConfirmWithContext(ctx, m.Exchange, m.RoutingKey, false, false, amqp.Publishing{
		ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: m.Envelope.ID,
		Type: m.Envelope.Type, Timestamp: m.Envelope.OccurredAt, Body: body, Expiration: expiration(m.Expires),
	})
	if err != nil {
		return nil, fmt.Errorf("rabbitmq: publish: %w", err)
	}
	return c, nil
}

// confirmed waits until RabbitMQ holds a message.
func confirmed(ctx context.Context, c *amqp.DeferredConfirmation) error {
	held, err := c.WaitContext(ctx)
	if err != nil {
		return fmt.Errorf("rabbitmq: confirm: %w", err)
	}
	if !held {
		return errors.New("rabbitmq: a message was refused")
	}
	return nil
}

// expiration is a message's TTL as AMQP writes it, or none.
func expiration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return strconv.FormatInt(d.Milliseconds(), 10)
}
