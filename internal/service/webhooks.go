package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
)

// Webhooks (FR-047) tell a company's own systems when its shipments change.
// A message is written to an outbox with the change that causes it, as
// texts and emails are, and sent after commit by a loop that retries.
// Messages follow the Standard Webhooks specification
// (https://www.standardwebhooks.com): the webhook-id, webhook-timestamp
// and webhook-signature headers, signed with the endpoint's whsec_ secret,
// so a receiver can check them with any of that specification's libraries.

// The events an endpoint can ask for (AC-047.1).
const (
	WebhookShipmentCreated = "shipment.created"
	WebhookStatusChanged   = "shipment.status_changed"
	WebhookDelivered       = "shipment.delivered"
	WebhookIssueReported   = "shipment.issue_reported"
	// WebhookTest is the message the endpoint's page sends on request.
	WebhookTest = "test"
)

// WebhookEvents are the events an endpoint can ask for, in the order the
// page lists them.
var WebhookEvents = []string{WebhookShipmentCreated, WebhookStatusChanged, WebhookDelivered, WebhookIssueReported}

const (
	// MaxWebhookEndpoints is how many a company can have.
	MaxWebhookEndpoints = 5
	// webhookTimeout is how long a receiver has to answer.
	webhookTimeout = 10 * time.Second
	// retainWebhooks is how long sent messages are kept for the endpoint's
	// page. They carry customers' names and phones.
	retainWebhooks = 30 * 24 * time.Hour
)

// webhookBackoff spaces the retries of a message whose receiver didn't
// answer 2xx: seven attempts over about a day.
var webhookBackoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// WebhookService manages a company's endpoints and sends their messages.
type WebhookService struct {
	*core
	client *http.Client
}

func newWebhookService(c *core) *WebhookService {
	return &WebhookService{core: c, client: webhookClient(c.cfg.PrivateWebhooks)}
}

// webhookClient is the client messages go out with. It follows no
// redirects and uses no proxy, and unless private is set it connects only
// to public addresses, checked as it connects so that a name can't point
// at the server's own network after it was checked.
func webhookClient(private bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if !private {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || !publicAddr(ip) {
				return errPrivateAddress
			}
			return nil
		}
	}
	return &http.Client{
		Timeout: webhookTimeout,
		Transport: tracing.Transport("webhook", &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: webhookTimeout,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       time.Minute,
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var errPrivateAddress = errors.New("the address is not on the public internet")

// Ranges that are neither private nor loopback by Go's definitions but
// still don't belong to the public internet.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64, which could reach any of the above
	netip.MustParsePrefix("2001:db8::/32"),
}

// publicAddr reports whether ip is on the public internet.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// checkWebhookURL checks an endpoint's address as it is entered.
func (s *WebhookService) checkWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") || len(raw) > 500 {
		return "", invalid("url", "Enter the full address, starting with https://.")
	}
	if u.User != nil {
		return "", invalid("url", "Leave the user name and password out of the address: check the signature instead.")
	}
	u.Fragment = ""
	if s.cfg.PrivateWebhooks {
		return u.String(), nil
	}
	if u.Scheme != "https" {
		return "", invalid("url", "The address must start with https://, so that what is sent can't be read on the way.")
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicAddr(ip) {
			return "", invalid("url", "The address must be on the public internet.")
		}
	} else if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") {
		return "", invalid("url", "The address must be on the public internet.")
	}
	return u.String(), nil
}

func checkWebhookEvents(events []string) ([]string, error) {
	var out []string
	for _, e := range WebhookEvents {
		if slices.Contains(events, e) {
			out = append(out, e)
		}
	}
	if len(out) == 0 || len(out) != len(slices.Compact(slices.Sorted(slices.Values(events)))) {
		return nil, invalid("events", "Choose at least one event.")
	}
	return out, nil
}

// newWebhookSecret is a secret in the Standard Webhooks form: whsec_ and
// 24 random bytes in base64.
func newWebhookSecret() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return "whsec_" + base64.StdEncoding.EncodeToString(b)
}

// SignWebhook is the webhook-signature header for a message: HMAC-SHA256,
// keyed by the secret's bytes, of its id, timestamp and body joined by
// dots.
func SignWebhook(secret, id string, at time.Time, body []byte) string {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil {
		key = []byte(secret)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + strconv.FormatInt(at.Unix(), 10) + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// ---------------------------------------------------------------------------
// Endpoints
// ---------------------------------------------------------------------------

// Endpoints lists a company's endpoints with how each is doing.
func (s *WebhookService) Endpoints(ctx context.Context, tenantID uuid.UUID) ([]db.ListWebhookEndpointsRow, error) {
	return s.q.ListWebhookEndpoints(ctx, tenantID)
}

// Endpoint is one of a company's endpoints.
func (s *WebhookService) Endpoint(ctx context.Context, tenantID, id uuid.UUID) (db.WebhookEndpoint, error) {
	e, err := s.q.GetWebhookEndpoint(ctx, db.GetWebhookEndpointParams{ID: id, TenantID: tenantID})
	if isNoRows(err) {
		return e, notFound("That webhook doesn't exist.")
	}
	return e, err
}

// Deliveries is a page of the messages sent to an endpoint, newest first,
// and whether there are older ones.
func (s *WebhookService) Deliveries(ctx context.Context, tenantID, endpointID uuid.UUID, page, perPage int) (rows []db.ListWebhookDeliveriesRow, more bool, err error) {
	limit, offset := pageBounds(page, perPage)
	rows, err = s.q.ListWebhookDeliveries(ctx, db.ListWebhookDeliveriesParams{EndpointID: endpointID, TenantID: tenantID, Limit: limit + 1, Offset: offset})
	if len(rows) > int(limit) {
		return rows[:limit], true, err
	}
	return rows, false, err
}

// CreateEndpoint adds an endpoint (AC-047.2).
func (s *WebhookService) CreateEndpoint(ctx context.Context, p *Principal, rawURL string, events []string, ci ClientInfo) (db.WebhookEndpoint, error) {
	if !p.CanManageCompany() {
		return db.WebhookEndpoint{}, ErrUnauthorized
	}
	u, err := s.checkWebhookURL(rawURL)
	if err != nil {
		return db.WebhookEndpoint{}, err
	}
	ev, err := checkWebhookEvents(events)
	if err != nil {
		return db.WebhookEndpoint{}, err
	}
	var out db.WebhookEndpoint
	err = s.tx(ctx, func(q *db.Queries, _ *database.Tx) error {
		if _, err := q.GetTenantForUpdate(ctx, p.TenantID); err != nil {
			return err
		}
		n, err := q.CountWebhookEndpoints(ctx, p.TenantID)
		if err != nil {
			return err
		}
		if n >= MaxWebhookEndpoints {
			return limitReached(fmt.Sprintf("A company can have %d webhooks. Remove one that is no longer used.", MaxWebhookEndpoints))
		}
		out, err = q.CreateWebhookEndpoint(ctx, db.CreateWebhookEndpointParams{
			TenantID: p.TenantID, Url: u, Events: ev, Secret: newWebhookSecret(), CreatedBy: database.OrNull(p.UserID),
		})
		if err != nil {
			return err
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "webhook_created", "webhook", out.ID, nil, map[string]any{"url": u, "events": ev})
		return nil
	})
	return out, err
}

// UpdateEndpoint changes an endpoint's address or events. Messages still
// waiting go to the new address.
func (s *WebhookService) UpdateEndpoint(ctx context.Context, p *Principal, id uuid.UUID, change func(rawURL *string, events *[]string), ci ClientInfo) (db.WebhookEndpoint, error) {
	if !p.CanManageCompany() {
		return db.WebhookEndpoint{}, ErrUnauthorized
	}
	var out db.WebhookEndpoint
	err := s.tx(ctx, func(q *db.Queries, _ *database.Tx) error {
		cur, err := q.GetWebhookEndpointForUpdate(ctx, db.GetWebhookEndpointForUpdateParams{ID: id, TenantID: p.TenantID})
		if isNoRows(err) {
			return notFound("That webhook doesn't exist.")
		}
		if err != nil {
			return err
		}
		if err := CheckVersion(ctx, cur.Version); err != nil {
			return err
		}
		rawURL, events := cur.Url, cur.Events
		change(&rawURL, &events)
		u, err := s.checkWebhookURL(rawURL)
		if err != nil {
			return err
		}
		ev, err := checkWebhookEvents(events)
		if err != nil {
			return err
		}
		out, err = q.UpdateWebhookEndpoint(ctx, db.UpdateWebhookEndpointParams{ID: id, TenantID: p.TenantID, Url: u, Events: ev})
		if err != nil {
			return err
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "webhook_updated", "webhook", id,
			map[string]any{"url": cur.Url, "events": cur.Events}, map[string]any{"url": out.Url, "events": out.Events})
		return nil
	})
	return out, err
}

// SetActive pauses an endpoint or sends to it again. A paused endpoint's
// messages are still written, and wait for it.
func (s *WebhookService) SetActive(ctx context.Context, p *Principal, id uuid.UUID, active bool, ci ClientInfo) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	e, err := s.q.SetWebhookEndpointActive(ctx, db.SetWebhookEndpointActiveParams{ID: id, TenantID: p.TenantID, Active: active})
	if isNoRows(err) {
		return notFound("That webhook doesn't exist.")
	}
	if err != nil {
		return err
	}
	action := audit.Action("webhook_paused")
	if active {
		action = "webhook_resumed"
		s.work.Wake(ctx, work.Webhooks)
	}
	s.audit(ctx, s.q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), action, "webhook", e.ID, nil, map[string]any{"url": e.Url})
	return nil
}

// RollSecret gives an endpoint a new secret. Messages are signed with it
// from now on, retries of older ones included.
func (s *WebhookService) RollSecret(ctx context.Context, p *Principal, id uuid.UUID, ci ClientInfo) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	e, err := s.q.SetWebhookSecret(ctx, db.SetWebhookSecretParams{ID: id, TenantID: p.TenantID, Secret: newWebhookSecret()})
	if isNoRows(err) {
		return notFound("That webhook doesn't exist.")
	}
	if err != nil {
		return err
	}
	s.audit(ctx, s.q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "webhook_secret_rolled", "webhook", e.ID, nil, map[string]any{"url": e.Url})
	return nil
}

// DeleteEndpoint removes an endpoint and its messages.
func (s *WebhookService) DeleteEndpoint(ctx context.Context, p *Principal, id uuid.UUID, ci ClientInfo) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	e, err := s.q.DeleteWebhookEndpoint(ctx, db.DeleteWebhookEndpointParams{ID: id, TenantID: p.TenantID})
	if isNoRows(err) {
		return notFound("That webhook doesn't exist.")
	}
	if err != nil {
		return err
	}
	s.audit(ctx, s.q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "webhook_deleted", "webhook", e.ID, map[string]any{"url": e.Url, "events": e.Events}, nil)
	return nil
}

// SendTest sends an endpoint a test message, whatever events it asked for.
func (s *WebhookService) SendTest(ctx context.Context, p *Principal, id uuid.UUID) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	e, err := s.Endpoint(ctx, p.TenantID, id)
	if err != nil {
		return err
	}
	eventID := uuid.New()
	body := webhookBody(WebhookTest, s.now(), map[string]any{
		"message": "A test from " + s.cfg.AppName + ", sent from the webhook's page by " + p.Name + ".",
	})
	row, err := s.q.EnqueueWebhookTo(ctx, db.EnqueueWebhookToParams{
		TenantID: p.TenantID, EndpointID: e.ID, EventID: eventID, EventType: WebhookTest, Payload: body,
	})
	if err != nil {
		return err
	}
	s.work.Give(ctx, work.Webhooks, []uuid.UUID{row.ID})
	return nil
}

// Resend sends a delivered or failed message again, from the start of its
// retries (AC-047.4).
func (s *WebhookService) Resend(ctx context.Context, p *Principal, endpointID, deliveryID uuid.UUID) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	row, err := s.q.ResendWebhook(ctx, db.ResendWebhookParams{ID: deliveryID, TenantID: p.TenantID, EndpointID: endpointID})
	if isNoRows(err) {
		return notFound("That message doesn't exist or is still being sent.")
	}
	if err != nil {
		return err
	}
	s.work.Give(ctx, work.Webhooks, []uuid.UUID{row.ID})
	return nil
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

func webhookBody(eventType string, at time.Time, data any) []byte {
	return mustJSON(map[string]any{"type": eventType, "timestamp": at.UTC().Format(time.RFC3339), "data": data})
}

// webhookTypes are the webhook events a shipment event is: none for most,
// and two for a delivery or a problem, which are status changes as well.
func webhookTypes(e shipments.Change) []string {
	switch e.Type {
	case "created":
		return []string{WebhookShipmentCreated}
	case "customer_issue":
		return []string{WebhookIssueReported}
	case "status_changed":
		if e.From == e.To {
			return nil
		}
		out := []string{WebhookStatusChanged}
		switch e.To {
		case model.StatusDelivered:
			out = append(out, WebhookDelivered)
		case model.StatusIssue:
			out = append(out, WebhookIssueReported)
		}
		return out
	}
	return nil
}

// webhooksFor writes the webhooks a shipment's event calls for, in the
// transaction of the change: it subscribes to shipment.* on the bus.
func (c *core) webhooksFor(ctx context.Context, tx *database.Tx, ev events.Event) error {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("%s carries %T, not a shipments.Changed", ev.Type, ev.Payload)
	}
	c.enqueueWebhooks(ctx, db.New(tx), tx, m.Actor, m.Shipment, m.Change, m.OccurredAt)
	return nil
}

// enqueueWebhooks writes a message for each endpoint that asked for what
// happened, in tx, and wakes the sender after the commit. A failure is
// logged: the change must not fail because of it.
func (c *core) enqueueWebhooks(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, sh shipments.Shipment, e shipments.Change, at time.Time) {
	types := webhookTypes(e)
	if len(types) == 0 || c.webhooks == nil {
		return
	}
	// In English: a company's systems have no language of their own.
	event := shipments.NewEventJSON(text.English, e.Type, e.From, e.To, e.Reason)
	event.Note, event.Source, event.Actor, event.Lat, event.Lng, event.At = e.Note, a.Source, a.Name, e.Lat, e.Lng, at.UTC()
	data := map[string]any{"shipment": shipments.AsJSON(sh, c.cfg.BaseURL, text.English), "event": event}
	var sent []uuid.UUID
	for _, t := range types {
		ids, err := q.EnqueueWebhooks(ctx, db.EnqueueWebhooksParams{
			EventID: uuid.New(), EventType: t, ShipmentID: database.OrNull(sh.ID), Payload: webhookBody(t, at, data), TenantID: sh.TenantID,
		})
		if err != nil {
			c.log.ErrorContext(ctx, "enqueue webhook", logger.Err(err), slog.String("event", t))
			return
		}
		sent = append(sent, ids...)
	}
	if len(sent) > 0 {
		tx.AfterCommit(func() { c.work.Give(ctx, work.Webhooks, sent) })
	}
}

// Run sends queued messages until ctx ends.
func (s *WebhookService) Run(ctx context.Context) {
	s.work.Run(ctx, work.Sender{Kind: work.Webhooks, Every: 10 * time.Second, Send: s.drain, Due: s.q.DueWebhookIDs})
}

// DeliverQueued sends the webhooks a webhook.deliver message names,
// webhookSenders at a time, stopping as the notify module's Texts.Deliver does.
func (s *WebhookService) DeliverQueued(ctx context.Context, ids []uuid.UUID) error {
	batch, err := s.q.ClaimWebhooksByIDs(context.WithoutCancel(ctx), ids)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, webhookSenders)
	for i, m := range batch {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			wg.Wait()
			s.release(batch[i:])
			return ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slots }()
			s.deliver(ctx, m)
		})
	}
	wg.Wait()
	return nil
}

// webhookSenders is how many messages go out at once, so that one slow
// receiver doesn't hold up every other company's.
const webhookSenders = 8

// drain sends what is due, stopping as the notify module's email does.
func (s *WebhookService) drain(ctx context.Context) {
	for ctx.Err() == nil {
		batch, err := s.q.ClaimQueuedWebhooks(context.WithoutCancel(ctx), 20)
		if err != nil {
			s.log.ErrorContext(ctx, "claim queued webhooks", logger.Err(err))
			return
		}
		if len(batch) == 0 {
			return
		}
		var wg sync.WaitGroup
		slots := make(chan struct{}, webhookSenders)
		for i, m := range batch {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				s.release(batch[i:])
				break
			}
			wg.Go(func() {
				defer func() { <-slots }()
				s.deliver(ctx, m)
			})
		}
		wg.Wait()
	}
}

func (s *WebhookService) release(batch []db.WebhookDelivery) {
	ids := make([]uuid.UUID, len(batch))
	for i, m := range batch {
		ids[i] = m.ID
	}
	ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.Background()), 5*time.Second)
	defer cancel()
	if err := s.q.ReleaseWebhooks(ctx, ids); err != nil {
		s.log.WarnContext(ctx, "hand back claimed webhooks", logger.Err(err), slog.Int("webhooks", len(ids)))
	}
}

// deliver sends one message and records how it went (AC-047.4).
func (s *WebhookService) deliver(ctx context.Context, m db.WebhookDelivery) {
	// Claimed with every company's, and sent as its own company's work: to
	// no other's address, signed with no other's secret.
	ctx = database.ForCompany(context.WithoutCancel(ctx), m.TenantID)
	target, err := s.q.GetWebhookTarget(ctx, m.EndpointID)
	if err != nil {
		s.log.ErrorContext(ctx, "read webhook endpoint", logger.Err(err))
		s.release([]db.WebhookDelivery{m})
		return
	}
	if !target.Active { // paused between the claim and now
		s.release([]db.WebhookDelivery{m})
		return
	}
	status, body, took, err := s.post(ctx, target.Url, target.Secret, m)
	ms := int32(min(took.Milliseconds(), 1<<30))
	var code *int32
	if status != 0 {
		code = ptr(int32(status))
	}
	var respBody *string
	if body != "" {
		respBody = &body
	}
	if err == nil && status >= 200 && status < 300 {
		metrics.Messages.WithLabelValues("webhook", "http", "sent").Inc()
		if err := s.q.MarkWebhookDelivered(ctx, db.MarkWebhookDeliveredParams{ID: m.ID, ResponseStatus: code, ResponseBody: respBody, DurationMs: &ms}); err != nil {
			s.log.ErrorContext(ctx, "mark webhook delivered", logger.Err(err))
		}
		return
	}
	msg := fmt.Sprintf("The receiver answered %d %s.", status, http.StatusText(status))
	if err != nil {
		msg = webhookError(err)
	}
	if int(m.Attempts) > len(webhookBackoff) {
		metrics.Messages.WithLabelValues("webhook", "http", "failed").Inc()
		if err := s.q.MarkWebhookFailed(ctx, db.MarkWebhookFailedParams{ID: m.ID, ResponseStatus: code, ResponseBody: respBody, DurationMs: &ms, LastError: &msg}); err != nil {
			s.log.ErrorContext(ctx, "mark webhook failed", logger.Err(err))
		}
		return
	}
	metrics.Messages.WithLabelValues("webhook", "http", "retry").Inc()
	next := s.now().Add(webhookBackoff[m.Attempts-1])
	err = s.q.MarkWebhookRetry(ctx, db.MarkWebhookRetryParams{
		ID: m.ID, ResponseStatus: code, ResponseBody: respBody, DurationMs: &ms, LastError: &msg, NextAttemptAt: next,
	})
	if err != nil {
		s.log.ErrorContext(ctx, "mark webhook to be tried again", logger.Err(err))
	}
}

// post sends a message, returning the answer's status and the start of
// its body.
func (s *WebhookService) post(ctx context.Context, target, secret string, m db.WebhookDelivery) (int, string, time.Duration, error) {
	id := m.EventID.String()
	at := s.now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(m.Payload))
	if err != nil {
		return 0, "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", s.cfg.AppName+"-Webhooks/1")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(at.Unix(), 10))
	req.Header.Set("webhook-signature", SignWebhook(secret, id, at, m.Payload))
	start := time.Now()
	res, err := s.client.Do(req)
	if err != nil {
		return 0, "", time.Since(start), err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	took := time.Since(start)
	return res.StatusCode, answerBegins(raw), took, nil
}

// answerBegins is how an answer begins, as it is kept: without what isn't text, and
// without the NULs of one in UTF-16, which Postgres refuses.
func answerBegins(raw []byte) string {
	body := strings.ReplaceAll(strings.ToValidUTF8(string(raw), ""), "\x00", "")
	if utf8.RuneCountInString(body) > 500 {
		body = string([]rune(body)[:500]) + "…"
	}
	return body
}

// webhookError says in a sentence why a message couldn't be sent.
func webhookError(err error) string {
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.Is(err, errPrivateAddress):
		return "The address leads to a private network, which webhooks don't reach."
	case errors.As(err, &dns):
		return "The address's name couldn't be found (" + dns.Name + ")."
	case errors.As(err, &ne) && ne.Timeout():
		return fmt.Sprintf("The receiver didn't answer within %d seconds.", int(webhookTimeout.Seconds()))
	case errors.Is(err, syscall.ECONNREFUSED):
		return "The receiver refused the connection."
	}
	return truncate(err.Error(), 300)
}

// The states of a message to a webhook.
const (
	WebhookSent     = "delivered"
	WebhookFailed   = "failed"
	WebhookSending  = "sending"
	WebhookRetrying = "retrying"
	WebhookWaiting  = "waiting"
	WebhookPaused   = "paused"
)

// WebhookStates are those states.
var WebhookStates = []string{WebhookSent, WebhookFailed, WebhookSending, WebhookRetrying, WebhookWaiting, WebhookPaused}

// WebhookState is how a message to a webhook is doing; active is whether
// the webhook is, since a paused one's messages wait.
func WebhookState(status string, attempts int32, active bool) string {
	switch {
	case status != "queued":
		return status
	case !active:
		return WebhookPaused
	case attempts > 0:
		return WebhookRetrying
	}
	return WebhookWaiting
}
