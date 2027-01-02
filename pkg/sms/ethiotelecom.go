package sms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// gatewayTimeout is how long the gateway has to answer.
	gatewayTimeout = 25 * time.Second
	// maxAnswer is the most of an answer that is read.
	maxAnswer = 64 << 10
)

// EthioTelecom sends through an HTTP SMS gateway: a token from
// POST /auth/token, then POST /sms/send for each message. Ethio telecom
// publishes no HTTP API, so these calls are Kiflet's side of the contract,
// to be matched to the one signed with the gateway. Delivery reports and
// texts from phones come back through Kiflet's webhooks.
//
// Each Send is one attempt, retried once with a new token when the gateway
// says the token is no longer valid. Other retries are the outbox's.
type EthioTelecom struct {
	cfg    EthioTelecomConfig
	client *http.Client
	now    func() time.Time
	log    *slog.Logger

	mu      sync.Mutex
	token   string
	expires time.Time
}

// EthioTelecomConfig is the account at the gateway.
type EthioTelecomConfig struct {
	URL    string
	APIKey string
	// SenderID is whom the messages are from, as phones show it.
	SenderID string
}

// NewEthioTelecom makes the gateway's client.
func NewEthioTelecom(cfg EthioTelecomConfig, now func() time.Time, log *slog.Logger) *EthioTelecom {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &EthioTelecom{cfg: cfg, client: &http.Client{Timeout: gatewayTimeout}, now: now, log: log}
}

type (
	signIn struct {
		APIKey string `json:"api_key"`
	}
	signedIn struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
	}
	outgoing struct {
		To      string `json:"to"`
		From    string `json:"from"`
		Message string `json:"message"`
	}
	taken struct {
		MessageID string `json:"message_id"`
		Status    string `json:"status"`
		Error     string `json:"error,omitempty"`
	}
)

// Name is Provider's.
func (*EthioTelecom) Name() string { return "ethiotelecom" }

// Send hands a message to the gateway and returns the gateway's ID for it.
func (e *EthioTelecom) Send(ctx context.Context, to, message string) (string, error) {
	number, err := international(to)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRejected, err)
	}
	token, err := e.tokenBut(ctx, "")
	if err != nil {
		return "", err
	}
	id, err := e.send(ctx, token, number, message)
	if errors.Is(err, errTokenRefused) {
		if token, err = e.tokenBut(ctx, token); err == nil {
			id, err = e.send(ctx, token, number, message)
		}
	}
	if err != nil {
		return "", err
	}
	e.log.DebugContext(ctx, "SMS accepted", slog.String("message_id", id), slog.String("provider", e.Name()))
	return id, nil
}

// errTokenRefused is the gateway answering 401 to a message.
var errTokenRefused = errors.New("the gateway refused the token")

func (e *EthioTelecom) send(ctx context.Context, token, to, message string) (string, error) {
	status, answer, err := e.post(ctx, "/sms/send", token, outgoing{To: to, From: e.cfg.SenderID, Message: message})
	if err != nil {
		return "", fmt.Errorf("SMS gateway: %w", err)
	}
	if status == http.StatusUnauthorized {
		return "", errTokenRefused
	}
	if err := statusError(status, answer); err != nil {
		return "", err
	}
	var result taken
	if err := json.Unmarshal(answer, &result); err != nil {
		return "", fmt.Errorf("SMS gateway: unreadable answer: %w", err)
	}
	switch result.Status {
	case "success", "accepted", "queued":
		return result.MessageID, nil
	case "rejected", "invalid":
		return "", fmt.Errorf("%w: %s", ErrRejected, result.Error)
	}
	return "", fmt.Errorf("SMS gateway: status %q: %s", result.Status, result.Error)
}

// tokenBut returns a token valid for a few more minutes, asking for a new
// one when there is none, it is about to expire, or it is refused, the one
// the gateway has just turned down. Messages refused together sign in once:
// the first asks for a new token, and the others find it.
func (e *EthioTelecom) tokenBut(ctx context.Context, refused string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.token != "" && e.token != refused && e.now().Before(e.expires.Add(-time.Minute)) {
		return e.token, nil
	}
	status, answer, err := e.post(ctx, "/auth/token", "", signIn{APIKey: e.cfg.APIKey})
	if err != nil {
		return "", fmt.Errorf("SMS gateway login: %w", err)
	}
	if status != http.StatusOK {
		// A refused key is the deployment's to fix, but the messages
		// should wait for it rather than be dropped.
		return "", fmt.Errorf("SMS gateway login: status %d: %s", status, excerpt(answer))
	}
	var in signedIn
	if err := json.Unmarshal(answer, &in); err != nil {
		return "", fmt.Errorf("SMS gateway login: unreadable answer: %w", err)
	}
	if in.Token == "" {
		return "", errors.New("SMS gateway login: no token in the answer")
	}
	e.token, e.expires = in.Token, e.now().Add(time.Duration(in.ExpiresIn)*time.Second)
	e.log.InfoContext(ctx, "signed in to the SMS gateway", slog.Int("expires_in", in.ExpiresIn))
	return e.token, nil
}

// post sends v to the gateway, with a token when there is one, and returns what it answered.
func (e *EthioTelecom) post(ctx context.Context, path, token string, v any) (status int, answer []byte, err error) {
	body, err := json.Marshal(v)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if ok := resp.StatusCode < http.StatusMultipleChoices; ok && err != nil {
		return 0, nil, fmt.Errorf("read the answer: %w", err)
	}
	// Of a refusal, the status says enough when its words were cut off.
	return resp.StatusCode, answer, nil
}

// statusError classifies a gateway's HTTP answer: success, a message it
// refuses for good (ErrRejected), or a failure worth trying again.
func statusError(status int, body []byte) error {
	switch {
	case status < http.StatusMultipleChoices:
		return nil
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests,
		status >= http.StatusInternalServerError:
		return fmt.Errorf("SMS gateway: status %d: %s", status, excerpt(body))
	default:
		return fmt.Errorf("%w: status %d: %s", ErrRejected, status, excerpt(body))
	}
}

// excerpt is the beginning of an answer, for an error.
func excerpt(b []byte) string {
	const most = 200
	s := strings.TrimSpace(string(b))
	if len(s) > most {
		s = s[:most] + "…"
	}
	return s
}
