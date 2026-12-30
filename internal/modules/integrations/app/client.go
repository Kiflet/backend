package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"syscall"
	"time"

	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// answerTimeout is how long a receiver has to answer.
	answerTimeout = 10 * time.Second
	// connectTimeout is how long connecting may take, and agreeing on encryption.
	connectTimeout = 5 * time.Second
	// connectionsKept are those kept open to each receiver, for idleTimeout.
	connectionsKept = 2
	idleTimeout     = time.Minute
	// answerRead is how much of an answer is read, in bytes.
	answerRead = 2048
)

// errPrivate is an address that a webhook may not lead to.
var errPrivate = errors.New("the address is not on the public internet")

// poster sends messages to webhooks.
type poster interface {
	post(ctx context.Context, url string, m message) (answer, error)
}

// message is one to send, signed.
type message struct {
	ID        string
	At        time.Time
	Signature string
	Body      []byte
}

// answer is a receiver's.
type answer struct {
	// Status is 0 when there was none.
	Status int32
	// Says is how it begins.
	Says string
	Took time.Duration
}

// taken says whether the receiver took the message.
func (a answer) taken() bool {
	return a.Status >= http.StatusOK && a.Status < http.StatusMultipleChoices
}

// client sends messages over HTTP.
type client struct {
	http *http.Client
	// name is what it calls itself.
	name string
	now  func() time.Time
}

// newClient makes a client for a product. It follows no redirects and goes through no
// proxy, and unless anywhere is true it connects only to the public internet. That is
// checked as it connects, so that a name can't come to lead to the server's own network
// after it was checked.
func newClient(product string, anywhere bool, now func() time.Time) *client {
	dialer := &net.Dialer{Timeout: connectTimeout}
	if !anywhere {
		dialer.Control = onlyPublic
	}
	return &client{name: product + "-Webhooks/1", now: now, http: &http.Client{
		Timeout: answerTimeout,
		Transport: tracing.Transport("webhook", &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   connectTimeout,
			ResponseHeaderTimeout: answerTimeout,
			MaxIdleConnsPerHost:   connectionsKept,
			IdleConnTimeout:       idleTimeout,
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// onlyPublic refuses to connect to an address that isn't on the public internet.
func onlyPublic(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil || !domain.IsPublic(to.Addr()) {
		return errPrivate
	}
	return nil
}

func (c *client) post(ctx context.Context, url string, m message) (answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(m.Body))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.name)
	req.Header.Set("Webhook-Id", m.ID)
	req.Header.Set("Webhook-Timestamp", strconv.FormatInt(m.At.Unix(), 10))
	req.Header.Set("Webhook-Signature", m.Signature)
	start := c.now()
	res, err := c.http.Do(req)
	if err != nil {
		return answer{Took: c.now().Sub(start)}, err
	}
	defer res.Body.Close()
	// What came of an answer that broke off says enough: its status has arrived.
	begins, _ := io.ReadAll(io.LimitReader(res.Body, answerRead)) //nolint:errcheck // as above
	return answer{
		Status: int32(res.StatusCode), Says: domain.AnswerBegins(begins), Took: c.now().Sub(start),
	}, nil
}

// whyNot says in a sentence why a message wasn't taken.
func whyNot(got answer, failure error) string {
	if failure == nil {
		return fmt.Sprintf("The receiver answered %d %s.", got.Status, http.StatusText(int(got.Status)))
	}
	if errors.Is(failure, errPrivate) {
		return "The address leads to a private network, which webhooks don't reach."
	}
	if unknown, ok := errors.AsType[*net.DNSError](failure); ok {
		return "The address's name couldn't be found (" + unknown.Name + ")."
	}
	if slow, ok := errors.AsType[net.Error](failure); ok && slow.Timeout() {
		return fmt.Sprintf("The receiver didn't answer within %d seconds.", int(answerTimeout.Seconds()))
	}
	if errors.Is(failure, syscall.ECONNREFUSED) {
		return "The receiver refused the connection."
	}
	return domain.Reason(failure.Error())
}
