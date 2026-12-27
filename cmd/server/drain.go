package main

import (
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// drainFor is how long a stopping server behind a proxy goes on answering
// on the connections it has.
const drainFor = 5 * time.Second

// drain is the server's handler, which can ask its callers to leave before
// the server stops. The proxy keeps connections open for the next request,
// and one sent just as the server closes them is lost: a form or a phone's
// sync may have been acted on, so the proxy can't send it again. A new
// connection that is refused is another matter: nothing was sent, so the
// proxy tries another instance and leaves this one alone.
type drain struct {
	next http.Handler
	on   atomic.Bool
}

func (d *drain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.on.Load() {
		// Answered as ever, on a connection that ends with the answer.
		w.Header().Set("Connection", "close")
	}
	d.next.ServeHTTP(w, r)
}

// start refuses new connections, and returns once the ones there are have
// had time to end.
func (d *drain) start(l net.Listener) {
	d.on.Store(true)
	_ = l.Close()
	time.Sleep(drainFor)
}
