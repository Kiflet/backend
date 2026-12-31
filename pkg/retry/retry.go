// Package retry keeps a connection: it makes it again when it is lost.
package retry

import (
	"context"
	"time"
)

const (
	// first is the wait after a loss, which doubles with each failure up to longest.
	first   = time.Second
	longest = 30 * time.Second
	// held is how long a connection must have lasted for its loss to be news,
	// and not one more failure: a try to connect gives up sooner.
	held = 15 * time.Second
)

// Keep calls run, which connects and returns when the connection is lost,
// again and again until ctx ends. It waits a second before the next, twice as
// long after each failure up to half a minute, and a second again after a
// connection that held: however often one was lost before, the next loss is
// over as soon as it can be. lost is told of each, and of the wait.
func Keep(ctx context.Context, run func(context.Context) error, lost func(err error, wait time.Duration)) {
	wait := first
	for ctx.Err() == nil {
		began := time.Now() //nolint:forbidigo // a measure of time gone by, not a date
		err := run(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) >= held {
			wait = first
		}
		lost(err, wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, longest)
	}
}
