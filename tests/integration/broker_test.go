//go:build integration

package integration

// The app with RabbitMQ (docs/architecture.md, section 6): GPS fixes go
// through tracking.ingest, live updates cross instances on kiflet.live,
// and shipment events leave event_outbox for kiflet.events.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	integrationsdomain "github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/logger"
)

// rabbitImage is the version deployments/ runs.
const rabbitImage = "rabbitmq:4.4-management-alpine"

// sharedRabbitMQ starts one RabbitMQ for the tests that need one; TestMain
// stops it.
var sharedRabbitMQ = sync.OnceValues(startRabbitMQ)

var stopRabbitMQ = func() {}

func startRabbitMQ() (string, error) {
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        rabbitImage,
			Env:          map[string]string{"RABBITMQ_DEFAULT_USER": "kiflet", "RABBITMQ_DEFAULT_PASS": "kiflet"},
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForLog("Server startup complete").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return "", err
	}
	stopRabbitMQ = func() { _ = c.Terminate(ctx, testcontainers.StopTimeout(time.Second)) }
	endpoint, err := c.PortEndpoint(ctx, "5672/tcp", "")
	if err != nil {
		return "", err
	}
	return "amqp://kiflet:kiflet@" + endpoint + "/", nil
}

func rabbitURL(t *testing.T) string {
	t.Helper()
	url, err := sharedRabbitMQ()
	if err != nil {
		t.Fatal(err)
	}
	return url
}

// withRabbitMQ runs the app with RabbitMQ, every worker on its queue.
func withRabbitMQ(url string) func(*setup) {
	return func(s *setup) {
		s.cfg.Queues.RabbitMQURL = url
		s.cfg.Queues.Tracking = config.Queue
		s.cfg.Queues.Live = config.Queue
		s.cfg.Queues.SMS = config.Queue
		s.cfg.Queues.Mail = config.Queue
		s.cfg.Queues.Jobs = config.Queue
		s.cfg.Queues.Webhooks = config.Queue
	}
}

// eventually fails the test if ok isn't true within ten seconds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("after 10 s: %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestRabbitMQ (operations): two instances on one RabbitMQ share its
// queues: texts, live updates and webhooks go through them, each event is
// published to kiflet.events, a resent sync stores its positions once, and
// what a request caused is in its trace.
func TestRabbitMQ(t *testing.T) {
	amqpURL := rabbitURL(t)
	spans := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	first, second := newEnv(t, withRabbitMQ(amqpURL), privateWebhooks), newEnv(t, withRabbitMQ(amqpURL), privateWebhooks)
	// Either instance's worker may send a text, as with one real provider:
	// each reads both stand-ins' outboxes.
	both := func(string) []console.Item { return append(first.inbox.Items(), second.inbox.Items()...) }
	first.texts, second.texts = both, both
	office := first.company("Rabbit Freight")
	other := first.company("Other Rabbit Freight")

	// Something listening to kiflet.events, as the consumers to come will.
	conn, err := amqp.Dial(amqpURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // closing
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(q.Name, "shipment.#", broker.Events, false, nil); err != nil {
		t.Fatal(err)
	}
	events, err := ch.Consume(q.Name, "", true, true, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("live updates cross instances", func(t *testing.T) {
		mine, theirs := office.live(), other.live()
		time.Sleep(300 * time.Millisecond) // the hub registers both
		id, _ := office.on(second).book("Addis Ababa", "Adama", "")
		want := "shipment " + id
		deadline := time.After(5 * time.Second)
		for got := ""; got != want; {
			select {
			case got = <-mine:
			case <-deadline:
				t.Fatalf("the dashboard on the first instance had no %q from the second", want)
			}
		}
		select {
		case m := <-theirs:
			t.Errorf("another company's dashboard was sent %q", m)
		case <-time.After(300 * time.Millisecond):
		}
	})

	// The company was signed up with a code texted through notify.sms.
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE purpose = 'otp' AND status = 'sent' AND phone = $1`, office.phone); n == 0 {
		t.Error("the sign-up code wasn't sent")
	}

	t.Run("webhooks through webhook.deliver, retried by the sweeper", func(t *testing.T) {
		rc := newReceiver(t)
		webhook := office.addWebhook(rc.srv.URL, integrationsdomain.ShipmentCreated)
		office.call(http.StatusOK, "POST", webhook+"/test", nil, nil)
		rc.next(integrationsdomain.Test)

		rc.answer.Store(http.StatusServiceUnavailable)
		id, _ := office.on(second).book("Addis Ababa", "Adama", "")
		if h := rc.next(integrationsdomain.ShipmentCreated); h.payload.Data.Shipment.ID != id {
			t.Fatalf("created: %s", h.Body)
		}
		eventually(t, "the failed message waiting for its retry", func() bool {
			return scalar[int64](t, `SELECT count(*) FROM webhook_deliveries WHERE shipment_id = $1 AND status = 'queued' AND attempts = 1`, id) == 1
		})
		// Its retry is due now rather than in a minute: the sweeper hands it
		// to RabbitMQ.
		rc.answer.Store(http.StatusOK)
		exec(t, `UPDATE webhook_deliveries SET next_attempt_at = NOW() WHERE shipment_id = $1`, id)
		if h := rc.next(integrationsdomain.ShipmentCreated); h.payload.Data.Shipment.ID != id {
			t.Fatalf("retried: %s", h.Body)
		}
		eventually(t, "the message delivered", func() bool {
			return scalar[int64](t, `SELECT count(*) FROM webhook_deliveries WHERE shipment_id = $1 AND status = 'delivered' AND attempts = 2`, id) == 1
		})
	})

	t.Run("a text whose message was lost", func(t *testing.T) {
		// As if RabbitMQ had lost the message: queued, and nothing published.
		smsID := scalar[string](t, `SELECT id::text FROM sms_messages WHERE phone = $1 AND status = 'sent' ORDER BY created_at DESC LIMIT 1`, office.phone)
		exec(t, `UPDATE sms_messages SET status = 'queued', attempts = 0, next_attempt_at = NOW(), sent_at = NULL WHERE id = $1`, smsID)
		eventually(t, "the sweeper's text sent", func() bool {
			return scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE id = $1 AND status = 'sent'`, smsID) == 1
		})
	})

	driverID, phone, pin := office.addDriver("Rabbit Driver")
	shipmentID, tracking := office.book("Addis Ababa", "Adama", driverID)

	t.Run("shipment events reach kiflet.events", func(t *testing.T) {
		deadline := time.After(10 * time.Second)
		for {
			select {
			case d := <-events:
				var env broker.Envelope
				if err := json.Unmarshal(d.Body, &env); err != nil {
					t.Fatalf("not an envelope: %s", d.Body)
				}
				var m shipments.Changed
				_ = json.Unmarshal(env.Payload, &m)
				if m.ShipmentID != shipmentID || env.Type != "shipment.created" {
					continue
				}
				if d.RoutingKey != "shipment.created" || env.Version != 1 || env.TenantID == "" || m.TrackingNumber != tracking || d.MessageId != env.ID {
					t.Errorf("event %s %+v %+v", d.RoutingKey, env, m)
				}
				// The event names the trace of the request that booked the
				// shipment, though the relay published it, and the text to
				// its driver is in the same one.
				inTrace := func(name string) bool {
					return slices.ContainsFunc(spans.Ended(), func(s sdktrace.ReadOnlySpan) bool {
						return s.Name() == name && strings.Contains(env.TraceID, s.SpanContext().TraceID().String())
					})
				}
				eventually(t, "the request and its text in the event's trace, "+env.TraceID, func() bool {
					return inTrace("POST /api/v1/shipments") && inTrace("handle notify.sms")
				})
				return
			case <-deadline:
				t.Fatal("no shipment.created for the new shipment")
			}
		}
	})
	eventually(t, "the shipment's events marked sent", func() bool {
		return scalar[int64](t, `SELECT count(*) FROM event_outbox WHERE payload->>'shipment_id' = $1 AND sent_at IS NULL`, shipmentID) == 0 &&
			scalar[int64](t, `SELECT count(*) FROM event_outbox WHERE payload->>'shipment_id' = $1`, shipmentID) > 0
	})

	t.Run("positions through tracking.ingest", func(t *testing.T) {
		d := first.signIn(phone, pin)
		if r := d.status(clientID(), shipmentID, "in_transit"); !r.Ok {
			t.Fatalf("depart: %+v", r)
		}
		now := time.Now()
		var locs []api.SyncLocation
		for i := range 30 {
			locs = append(locs, api.SyncLocation{
				ClientId: clientID(), ShipmentId: shipmentID, Lat: 9.0 + float64(i)*0.001, Lng: 38.75,
				RecordedAt: now.Add(time.Duration(i-30) * time.Minute),
			})
		}
		// One that can't be real, refused before the queue.
		locs = append(locs, api.SyncLocation{ClientId: clientID(), ShipmentId: shipmentID, Lat: 51.5, Lng: -0.1, RecordedAt: now})
		resp, code := d.sync(api.SyncRequest{Locations: locs})
		if code != 200 || resp.LocationsStored != 30 {
			t.Fatalf("sync: %d, %d stored, want 30", code, resp.LocationsStored)
		}
		eventually(t, "30 positions in tracking_events", func() bool {
			return scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1`, shipmentID) == 30
		})
		eventually(t, "the driver's newest position kept", func() bool {
			return scalar[bool](t, `SELECT EXISTS (SELECT 1 FROM driver_positions WHERE driver_id = $1 AND round(ST_Y(coordinates::geometry)::numeric, 3) = 9.029)`, driverID)
		})
		// The phone sends them again, not having heard back: nothing doubles.
		if _, code := d.sync(api.SyncRequest{Locations: locs[:30]}); code != 200 {
			t.Fatalf("sync again: %d", code)
		}
		time.Sleep(time.Second)
		if n := scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE shipment_id = $1`, shipmentID); n != 30 {
			t.Errorf("%d positions after the repeat, want 30", n)
		}
	})
}

// TestBrokerRetries (operations): a message whose handler fails is tried
// again after its queue's delay, and parked in the dead-letter queue after
// its last attempt; one that isn't an envelope is parked at once.
func TestBrokerRetries(t *testing.T) {
	url := rabbitURL(t)
	queue := broker.Queue{
		Name: "test.flaky", Bindings: []broker.Binding{{Exchange: broker.Commands, Key: "test.flaky"}},
		RetryAfter: 200 * time.Millisecond, MaxAttempts: 3,
	}
	broker.Topology = append(broker.Topology, queue)
	t.Cleanup(func() { broker.Topology = broker.Topology[:len(broker.Topology)-1] })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := broker.Dial(ctx, url, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var mu sync.Mutex
	tries := map[string][]int{}
	var handled atomic.Int32
	go b.Consume(ctx, queue.Name, 10, func(_ context.Context, batch []broker.Delivery) error {
		mu.Lock()
		defer mu.Unlock()
		var fail bool
		for _, d := range batch {
			var p struct{ Fail bool }
			_ = json.Unmarshal(d.Envelope.Payload, &p)
			tries[d.Envelope.ID] = append(tries[d.Envelope.ID], d.Attempt)
			fail = fail || p.Fail
		}
		if fail {
			return errors.New("refused")
		}
		handled.Add(int32(len(batch)))
		return nil
	})

	good, _ := broker.NewEnvelope("test.flaky", "", map[string]bool{"Fail": false})
	bad, _ := broker.NewEnvelope("test.flaky", "", map[string]bool{"Fail": true})
	if err := b.Publish(ctx, broker.Message{Exchange: broker.Commands, RoutingKey: "test.flaky", Envelope: good}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the good message handled", func() bool { return handled.Load() == 1 })
	if err := b.Publish(ctx, broker.Message{Exchange: broker.Commands, RoutingKey: "test.flaky", Envelope: bad}); err != nil {
		t.Fatal(err)
	}

	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // closing
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	// Not an envelope.
	if err := ch.Publish(broker.Commands, "test.flaky", false, false, amqp.Publishing{Body: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	dead := func() int {
		q, err := ch.QueueDeclarePassive("test.flaky.dead", true, false, false, false, amqp.Table{"x-queue-type": "quorum"})
		if err != nil {
			t.Fatal(err)
		}
		return q.Messages
	}
	eventually(t, "two messages parked", func() bool { return dead() == 2 })
	mu.Lock()
	if got := fmt.Sprint(tries[bad.ID]); got != "[1 2 3]" {
		t.Errorf("the failing message's attempts: %s, want [1 2 3]", got)
	}
	mu.Unlock()
	d, ok, err := ch.Get("test.flaky.dead", true)
	for ok && err == nil && d.MessageId != bad.ID {
		d, ok, err = ch.Get("test.flaky.dead", true)
	}
	if !ok || d.Headers["x-kiflet-error"] != "refused" {
		t.Errorf("parked message %q, headers %v", d.MessageId, d.Headers)
	}
	_, _ = ch.QueuePurge("test.flaky.dead", false)
}

// watched is a broker.Watched a test changes.
type watched struct {
	mu      sync.Mutex
	tenants []string
	changed chan struct{}
	heard   chan string
}

func (w *watched) Tenants() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.tenants)
}

func (w *watched) Changed() <-chan struct{} { return w.changed }

func (w *watched) Heard(tenantID string) { w.heard <- tenantID }

func (w *watched) Drop(tenantID string) bool { return !slices.Contains(w.Tenants(), tenantID) }

func (w *watched) Lost() {}

func (w *watched) set(tenants ...string) {
	w.mu.Lock()
	w.tenants = tenants
	w.mu.Unlock()
	w.changed <- struct{}{}
}

// TestLiveSubscriptions (operations): an instance is sent the live updates
// of the companies whose dashboards it holds, from the moment one opens, and
// not the others'.
func TestLiveSubscriptions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := broker.Dial(ctx, rabbitURL(t), logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	here, later, never := clientID(), clientID(), clientID()
	w := &watched{tenants: []string{here}, changed: make(chan struct{}, 1), heard: make(chan string, 2)}
	var mu sync.Mutex
	got := map[string]int{}
	go b.SubscribeLive(ctx, w, func(tenantID string, _ []byte) {
		mu.Lock()
		defer mu.Unlock()
		got[tenantID]++
	})
	count := func(tenant string) int {
		mu.Lock()
		defer mu.Unlock()
		return got[tenant]
	}
	publish := func(tenants ...string) {
		for _, tenant := range tenants {
			if err := b.PublishLive(ctx, tenant, []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	eventually(t, "the open company's updates", func() bool {
		publish(later, never, here)
		return count(here) > 0
	})
	if count(later) != 0 {
		t.Error("sent the updates of a company with no dashboard open")
	}
	if got := <-w.heard; got != here {
		t.Errorf("told of %s's updates, want %s's", got, here)
	}

	// Once it is told so, each of them comes: the first is not lost.
	w.set(here, later)
	select {
	case got := <-w.heard:
		if got != later {
			t.Errorf("told of %s's updates, want %s's", got, later)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not told that the updates come")
	}
	publish(never, later)
	eventually(t, "the first update of a company that opened a dashboard", func() bool { return count(later) > 0 })
	if count(never) != 0 {
		t.Error("sent the updates of a company with no dashboard open")
	}
}

// TestBrokerErrors (operations): a handler that names the messages that
// failed has only those tried again. One of the nodes it was given is away.
func TestBrokerErrors(t *testing.T) {
	queue := broker.Queue{
		Name: "test.each", Bindings: []broker.Binding{{Exchange: broker.Commands, Key: "test.each"}},
		RetryAfter: 100 * time.Millisecond, MaxAttempts: 2,
	}
	broker.Topology = append(broker.Topology, queue)
	t.Cleanup(func() { broker.Topology = broker.Topology[:len(broker.Topology)-1] })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := broker.Dial(ctx, "amqp://kiflet:kiflet@127.0.0.1:1/,"+rabbitURL(t), logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	envs := make([]broker.Envelope, 6)
	for i := range envs {
		envs[i], _ = broker.NewEnvelope("test.each", "", i)
		if err := b.Publish(ctx, broker.Message{Exchange: broker.Commands, RoutingKey: "test.each", Envelope: envs[i]}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	tries := map[string]int{}
	go b.Consume(ctx, queue.Name, 10, func(_ context.Context, batch []broker.Delivery) error {
		mu.Lock()
		defer mu.Unlock()
		errs := make(broker.Errors, len(batch))
		for i, d := range batch {
			tries[d.Envelope.ID]++
			if d.Envelope.ID == envs[3].ID && d.Attempt == 1 {
				errs[i] = errors.New("refused")
			}
		}
		return errs.Err()
	})
	eventually(t, "the failed message tried again", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return tries[envs[3].ID] == 2
	})
	mu.Lock()
	defer mu.Unlock()
	for i, env := range envs {
		if n := tries[env.ID]; i != 3 && n != 1 {
			t.Errorf("message %d handled %d times, want once", i, n)
		}
	}
}

// TestParkedMessages (operations): once what parked them is fixed, a queue's
// parked messages are put back and handled, each with all its attempts
// again; one that still fails is parked again rather than going round.
func TestParkedMessages(t *testing.T) {
	queue := broker.Queue{
		Name: "test.parked", Bindings: []broker.Binding{{Exchange: broker.Commands, Key: "test.parked"}},
		RetryAfter: 100 * time.Millisecond, MaxAttempts: 2,
	}
	broker.Topology = append(broker.Topology, queue)
	t.Cleanup(func() { broker.Topology = broker.Topology[:len(broker.Topology)-1] })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := broker.Dial(ctx, rabbitURL(t), logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var fixed atomic.Bool
	var mu sync.Mutex
	handled := map[string]int{} // by ID, the attempt that worked
	go b.Consume(ctx, queue.Name, 1, func(_ context.Context, batch []broker.Delivery) error {
		d := batch[0]
		var p struct{ Hopeless bool }
		_ = json.Unmarshal(d.Envelope.Payload, &p)
		if p.Hopeless || !fixed.Load() {
			return errors.New("refused")
		}
		mu.Lock()
		defer mu.Unlock()
		handled[d.Envelope.ID] = d.Attempt
		return nil
	})
	var ids []string
	for _, hopeless := range []bool{false, false, true} {
		env, _ := broker.NewEnvelope("test.parked", "", map[string]bool{"Hopeless": hopeless})
		if err := b.Publish(ctx, broker.Message{Exchange: broker.Commands, RoutingKey: "test.parked", Envelope: env}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, env.ID)
	}
	parked := func(want int) func() bool {
		return func() bool {
			n, err := b.Parked(ctx, queue.Name)
			if err != nil {
				t.Fatal(err)
			}
			return n == want
		}
	}
	eventually(t, "three messages parked", parked(3))

	fixed.Store(true)
	if n, err := b.RetryParked(ctx, queue.Name); err != nil || n != 3 {
		t.Fatalf("put back %d, %v, want 3", n, err)
	}
	eventually(t, "the two that can work handled", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return handled[ids[0]] == 1 && handled[ids[1]] == 1
	})
	eventually(t, "the third parked again", parked(1))
	if _, err := b.RetryParked(ctx, "no.such.queue"); err == nil {
		t.Error("a queue that doesn't exist was accepted")
	}
}

// TestScheduledJobs (operations): with two apps on RabbitMQ, one scheduler
// leads and names each timed job once on jobs.scheduled, and the workers run
// them: every job runs, and none twice.
func TestScheduledJobs(t *testing.T) {
	amqpURL := rabbitURL(t)
	runs := func() map[string]int64 {
		got := map[string]int64{}
		for _, name := range service.JobNames() {
			got[name] = scalar[int64](t, `SELECT COALESCE((SELECT runs FROM job_runs WHERE name = $1), 0)`, name)
		}
		return got
	}
	before := runs()
	first, second := newEnv(t, withRabbitMQ(amqpURL), withJobs), newEnv(t, withRabbitMQ(amqpURL), withJobs)

	within(t, 30*time.Second, "every job run", func() bool {
		now := runs()
		for name := range now {
			if now[name] == before[name] {
				return false
			}
		}
		return true
	})
	// Until the next minute, nothing runs again.
	time.Sleep(2 * time.Second)
	for name, n := range runs() {
		if n-before[name] != 1 {
			t.Errorf("%s ran %d times, want once", name, n-before[name])
		}
	}
	first.stop()
	second.stop()
}
