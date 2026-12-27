package retry

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// A connection that can't be made is tried less and less often, and one that
// held is made again after a second, whatever came before it.
func TestKeep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		// How long each connection lasts: six that fail, an hour, one that
		// fails, and an hour again.
		lasts := []time.Duration{0, 0, 0, 0, 0, 3 * time.Second, time.Hour, 0, time.Hour}
		gone := errors.New("gone")
		var waits []time.Duration
		n := 0
		Keep(ctx, func(context.Context) error {
			time.Sleep(lasts[n])
			n++
			return gone
		}, func(err error, wait time.Duration) {
			if !errors.Is(err, gone) {
				t.Errorf("lost: %v", err)
			}
			if waits = append(waits, wait); len(waits) == len(lasts) {
				cancel()
			}
		})
		s := time.Second
		if want := []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, s, 2 * s, s}; !slices.Equal(waits, want) {
			t.Errorf("waited %v, want %v", waits, want)
		}
	})
}

// It ends with its context, while connected and while waiting.
func TestKeepEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		Keep(ctx, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
			func(error, time.Duration) { t.Error("told of a loss as it ended") })

		ctx, cancel = context.WithCancel(t.Context())
		tries := 0
		Keep(ctx, func(context.Context) error { tries++; return errors.New("gone") },
			func(error, time.Duration) { cancel() })
		if tries != 1 {
			t.Errorf("%d tries after it ended", tries-1)
		}
	})
}
