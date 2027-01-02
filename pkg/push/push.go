// Package push sends notifications to phones through Expo's push service,
// which hands them to Google's and Apple's: or to the terminal in
// development.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/tracing"
)

// Message is a notification to one phone.
type Message struct {
	To      string // the phone's Expo push token
	Title   string
	Body    string
	Data    map[string]string // for the app
	Channel string            // Android's notification channel
	// Tag names what it is about: a newer push with the same tag takes the
	// place of one still showing.
	Tag string
	TTL time.Duration // how long to keep trying a phone that is off
}

// Ticket is what became of a message handed over: the ID to ask for its
// receipt by, or why it wasn't taken.
type Ticket struct {
	ID  string
	Err error
}

// ErrGone is a phone that no longer has the app, or no longer takes
// notifications: its token is of no more use.
var ErrGone = errors.New("the phone no longer takes notifications")

// The most messages in one Send, and IDs in one Receipts.
const (
	MaxMessages = 100
	MaxReceipts = 1000
)

// Sender hands notifications over.
type Sender interface {
	Name() string
	// Send hands over up to MaxMessages and returns a ticket for each, in
	// order. An error means none was taken: try again later.
	Send(ctx context.Context, msgs []Message) ([]Ticket, error)
	// Receipts says what became of up to MaxReceipts messages, by ticket
	// ID: nil for one Google or Apple took. One not known yet is missing.
	Receipts(ctx context.Context, ids []string) (map[string]error, error)
}

// Valid says whether a string looks like an Expo push token.
func Valid(token string) bool {
	inner, ok := strings.CutPrefix(token, "ExponentPushToken[")
	if !ok {
		inner, ok = strings.CutPrefix(token, "ExpoPushToken[")
	}
	inner, closed := strings.CutSuffix(inner, "]")
	return ok && closed && inner != "" && len(inner) <= 200 && !strings.ContainsAny(inner, "[] \t\r\n")
}

// Mock prints notifications to a console instead of sending them.
type Mock struct{ c *console.Console }

// NewMock returns a sender that prints to c.
func NewMock(c *console.Console) *Mock { return &Mock{c: c} }

// Name is Sender's.
func (*Mock) Name() string { return "mock" }

// Send prints the messages.
func (m *Mock) Send(_ context.Context, msgs []Message) ([]Ticket, error) {
	tickets := make([]Ticket, len(msgs))
	for _, msg := range msgs {
		data, err := json.Marshal(msg.Data)
		if err != nil {
			return nil, err
		}
		m.c.Print(console.Item{Kind: "push", To: msg.To, Title: msg.Title, Body: msg.Body + "\n" + string(data)})
	}
	return tickets, nil
}

// Receipts has none to give: nobody carried what was printed.
func (*Mock) Receipts(context.Context, []string) (map[string]error, error) {
	return map[string]error{}, nil
}

// ExpoURL is Expo's push service.
const ExpoURL = "https://exp.host/--/api/v2/push"

// Expo sends through Expo's push service
// (https://docs.expo.dev/push-notifications/sending-notifications/).
type Expo struct {
	url    string
	token  string
	client *http.Client
}

// NewExpo returns a sender to the service at url (ExpoURL when empty).
// accessToken, when set, goes with every request: Expo's account can be set
// to refuse any without it.
func NewExpo(url, accessToken string) *Expo {
	if url == "" {
		url = ExpoURL
	}
	return &Expo{
		url: strings.TrimRight(url, "/"), token: accessToken,
		client: &http.Client{Timeout: 20 * time.Second, Transport: tracing.Transport("expo", nil)},
	}
}

// Name is Sender's.
func (*Expo) Name() string { return "expo" }

// expoMessage has no collapseId: Google holds only four of those for a phone
// that is off, and a driver may have more loads than that.
type expoMessage struct {
	To        string            `json:"to"`
	Title     string            `json:"title"`
	Body      string            `json:"body"`
	Data      map[string]string `json:"data,omitempty"`
	ChannelID string            `json:"channelId,omitempty"`
	Sound     string            `json:"sound"`
	Priority  string            `json:"priority"`
	TTL       int               `json:"ttl,omitempty"`
	Tag       string            `json:"tag,omitempty"`
}

// expoResult is a ticket, or a receipt.
type expoResult struct {
	Status  string `json:"status"`
	ID      string `json:"id"`
	Message string `json:"message"`
	Details struct {
		Error string `json:"error"`
	} `json:"details"`
}

func (r expoResult) err() error {
	switch {
	case r.Status == "ok":
		return nil
	case r.Details.Error == "DeviceNotRegistered":
		return ErrGone
	case r.Details.Error != "":
		// Expo's message may name the token, so only its code is kept.
		return fmt.Errorf("expo: %s", r.Details.Error)
	}
	return errors.New("expo: refused, without a reason")
}

// Send is Sender's.
func (e *Expo) Send(ctx context.Context, msgs []Message) ([]Ticket, error) {
	if len(msgs) == 0 {
		return nil, nil
	}
	out := make([]expoMessage, len(msgs))
	for i, m := range msgs {
		out[i] = expoMessage{
			To: m.To, Title: m.Title, Body: m.Body, Data: m.Data, ChannelID: m.Channel,
			// High wakes a sleeping phone, as work and messages should.
			Sound: "default", Priority: "high", TTL: int(m.TTL.Seconds()), Tag: m.Tag,
		}
	}
	var results []expoResult
	if err := e.post(ctx, "/send", out, &results); err != nil {
		return nil, err
	}
	if len(results) != len(msgs) {
		return nil, fmt.Errorf("expo: %d answers for %d messages", len(results), len(msgs))
	}
	tickets := make([]Ticket, len(results))
	for i, r := range results {
		tickets[i] = Ticket{ID: r.ID, Err: r.err()}
	}
	return tickets, nil
}

// Receipts is Sender's.
func (e *Expo) Receipts(ctx context.Context, ids []string) (map[string]error, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var results map[string]expoResult
	if err := e.post(ctx, "/getReceipts", map[string][]string{"ids": ids}, &results); err != nil {
		return nil, err
	}
	out := make(map[string]error, len(results))
	for id, r := range results {
		out[id] = r.err()
	}
	return out, nil
}

// post calls the service and reads its answer's data into out.
func (e *Expo) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("expo: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("expo: %w", err)
	}
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	jsonErr := json.Unmarshal(raw, &answer)
	if resp.StatusCode != http.StatusOK || len(answer.Errors) > 0 {
		code := "no reason given"
		if len(answer.Errors) > 0 {
			code = answer.Errors[0].Code
		}
		return fmt.Errorf("expo: status %d (%s)", resp.StatusCode, code)
	}
	if jsonErr != nil {
		return fmt.Errorf("expo: %w", jsonErr)
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return fmt.Errorf("expo: %w", err)
	}
	return nil
}
