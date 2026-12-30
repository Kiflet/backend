// Package websocket keeps the dashboards' live feed: a Client is one
// browser's connection, and the Hub sends a company's updates to that
// company's clients.
package websocket

import (
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// writeWait is how long a browser has to take a message.
	writeWait = 10 * time.Second
	// pongWait is how long it may be silent, and pingPeriod how often it is asked
	// to answer.
	pongWait   = 60 * time.Second
	pingPeriod = 30 * time.Second
	// maxMessageSize is the most a browser may send, which has nothing to say.
	maxMessageSize = 512
	// clientBuffer is how many messages wait for a slow one.
	clientBuffer = 256
)

// Client is a dashboard's connection. It joins the Hub, and is then opened.
type Client struct {
	hub                 *Hub
	company, user, role string

	conn *websocket.Conn
	// send is what waits to be sent. The Hub closes it as the client leaves.
	send chan []byte
	// done is closed by disconnect, which may be called more than once.
	done       chan struct{}
	disconnect func()
}

// NewClient is a client without its connection yet, which Open gives it.
func NewClient(hub *Hub, company, user, role string) *Client {
	done := make(chan struct{})
	return &Client{
		hub: hub, company: company, user: user, role: role,
		send: make(chan []byte, clientBuffer), done: done, disconnect: sync.OnceFunc(func() { close(done) }),
	}
}

// Open starts sending the client what it has been sent since it joined, and what comes.
func (c *Client) Open(conn *websocket.Conn) {
	c.conn = conn
	go c.write()
	go c.read()
}

// Disconnect closes the connection.
func (c *Client) Disconnect() { c.disconnect() }

// Done is closed once the client has disconnected.
func (c *Client) Done() <-chan struct{} { return c.done }

// read listens for a browser that has gone, or no longer answers, and then has the
// client leave.
func (c *Client) read() {
	defer c.hub.Leave(c)
	defer c.conn.Close()

	c.conn.SetReadLimit(maxMessageSize)
	alive := func(string) error { return c.conn.SetReadDeadline(c.hub.now().Add(pongWait)) }
	c.conn.SetPongHandler(alive)
	err := alive("")
	for err == nil {
		_, _, err = c.conn.ReadMessage()
	}
}

// write sends what comes, until the client leaves or is disconnected.
func (c *Client) write() {
	defer c.disconnect()
	defer c.conn.Close()

	ping := time.NewTicker(pingPeriod)
	defer ping.Stop()
	var err error
	for err == nil {
		select {
		case <-c.done:
			c.goodbye()
			return
		case message, more := <-c.send:
			if !more {
				c.goodbye()
				return
			}
			// One JSON document per frame: the dashboard parses each frame
			// on its own, so messages must never be joined.
			err = c.put(websocket.TextMessage, message)
		case <-ping.C:
			err = c.put(websocket.PingMessage, nil)
		}
	}
}

func (c *Client) put(kind int, message []byte) error {
	if err := c.conn.SetWriteDeadline(c.hub.now().Add(writeWait)); err != nil {
		return err
	}
	return c.conn.WriteMessage(kind, message)
}

// goodbye tells the browser the connection is closing.
func (c *Client) goodbye() {
	//nolint:errcheck // a courtesy: the connection closes whether it arrives or not
	c.conn.WriteControl(websocket.CloseMessage, nil, c.hub.now().Add(writeWait))
}
