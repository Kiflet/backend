package work

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// TestSendDue: batch after batch is claimed until none is left, or the claim
// fails, or the worker is told to stop.
func TestSendDue(t *testing.T) {
	for name, tt := range map[string]struct {
		batches [][]int
		fails   error
		stopAt  int
		want    []int
	}{
		"until none is left":    {[][]int{{1, 2}, {3}}, nil, 0, []int{1, 2, 3}},
		"until the claim fails": {[][]int{{1}}, errAway, 0, []int{1}},
		"until told to stop":    {[][]int{{1, 2}, {3}}, nil, 2, []int{1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var sent []int
			err := SendDue(ctx, func(context.Context) ([]int, error) {
				if len(tt.batches) == 0 {
					return nil, tt.fails
				}
				next := tt.batches[0]
				tt.batches = tt.batches[1:]
				return next, nil
			}, func(_ context.Context, batch []int) {
				sent = append(sent, batch...)
				if slices.Contains(batch, tt.stopAt) {
					stop()
				}
			})
			if !errors.Is(err, tt.fails) || !slices.Equal(sent, tt.want) {
				t.Errorf("sent %v, %v; want %v, %v", sent, err, tt.want, tt.fails)
			}
		})
	}
}

// TestHandBack: what a worker has claimed is let go of although it was told to stop, and
// what the database says of it is passed on.
func TestHandBack(t *testing.T) {
	stopped, stop := context.WithCancel(t.Context())
	stop()
	mine := []uuid.UUID{uuid.New(), uuid.New()}
	err := HandBack(stopped, func(ctx context.Context, ids []uuid.UUID) error {
		if _, limited := ctx.Deadline(); ctx.Err() != nil || !limited || !slices.Equal(ids, mine) {
			t.Errorf("released %v with %v, limited: %v", ids, ctx.Err(), limited)
		}
		return errAway
	}, mine)
	if !errors.Is(err, errAway) {
		t.Errorf("got %v", err)
	}
}
