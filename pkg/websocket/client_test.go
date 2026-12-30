package websocket

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// connected is a client with its connection, and the browser's end of it.
func connected(t *testing.T, h *Hub, before ...string) (*Client, *websocket.Conn) {
	t.Helper()
	clients := make(chan *Client, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := joined(h, "a", "1")
		for _, m := range before {
			h.send(tenantMessage{"a", []byte(m)})
		}
		conn, err := new(websocket.Upgrader).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		c.Open(conn)
		clients <- c
	}))
	t.Cleanup(srv.Close)
	browser, res, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	t.Cleanup(func() { browser.Close() })
	if err := browser.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return <-clients, browser
}

func gone(t *testing.T, h *Hub, c *Client) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Error("the client isn't done")
	}
	for end := time.Now().Add(5 * time.Second); h.ClientCount() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the client hasn't left")
		}
	}
}

// TestClient: what comes while a client's connection opens is sent once it has, each
// message in a frame of its own.
func TestClient(t *testing.T) {
	h := newHub()
	c, browser := connected(t, h, "first", "second")
	h.send(tenantMessage{"a", []byte("third")})
	for _, want := range []string{"first", "second", "third"} {
		if _, got, err := browser.ReadMessage(); err != nil || string(got) != want {
			t.Fatalf("the browser read %q, %v; want %q", got, err, want)
		}
	}
	select {
	case <-c.Done():
		t.Error("done while it is open")
	default:
	}
	c.Disconnect()
	c.Disconnect() // again
	if _, _, err := browser.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNoStatusReceived) {
		t.Errorf("the browser was told %v, want a goodbye", err)
	}
	gone(t, h, c)
}

// TestBrowserGone: its client leaves, and is done.
func TestBrowserGone(t *testing.T) {
	h := newHub()
	c, browser := connected(t, h)
	browser.Close()
	gone(t, h, c)
}

// TestBrowserTalks: a browser has nothing to say, least of all at length.
func TestBrowserTalks(t *testing.T) {
	h := newHub()
	c, browser := connected(t, h)
	long := []byte(strings.Repeat("x", maxMessageSize+1))
	if err := browser.WriteMessage(websocket.TextMessage, long); err != nil {
		t.Fatal(err)
	}
	gone(t, h, c)
}
