package server

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/pkg/websocket"
)

// session is one whose state a test sets.
type session struct {
	active bool
	err    error
	asked  int
}

func (*session) Authenticate(context.Context, string, identity.SessionKind) (*identity.Principal, error) {
	return nil, errors.New("not asked for here")
}

func (s *session) Active(context.Context, uuid.UUID) (bool, error) {
	s.asked++
	return s.active, s.err
}

// A dashboard's live feed is closed soon after its session ends, and stays open while the
// session is good or can't be read.
func TestALiveFeedEndsWithItsSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		held := &session{active: true}
		log := slog.New(slog.DiscardHandler)
		s := &Server{Deps: Deps{Sessions: held, Log: log}}
		c := websocket.NewClient(websocket.NewHub(time.Now, log), "a company", "someone", "dispatcher")
		go s.watchSession(t.Context(), c, uuid.New())
		closed := func() bool {
			synctest.Wait()
			select {
			case <-c.Done():
				return true
			default:
				return false
			}
		}

		time.Sleep(2*sessionCheck + time.Second)
		if closed() || held.asked != 2 {
			t.Fatalf("with a good session: closed %v, asked %d times", closed(), held.asked)
		}
		held.active, held.err = false, errors.New("the database is away")
		time.Sleep(sessionCheck)
		if closed() {
			t.Fatal("closed because the session couldn't be read")
		}
		held.err = nil
		time.Sleep(sessionCheck)
		if !closed() {
			t.Fatal("still open after its session ended")
		}
	})
}

// Once the page has gone, no one asks about its session any more.
func TestAClosedFeedIsNotWatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		held := &session{active: true}
		log := slog.New(slog.DiscardHandler)
		s := &Server{Deps: Deps{Sessions: held, Log: log}}
		c := websocket.NewClient(websocket.NewHub(time.Now, log), "a company", "someone", "dispatcher")
		go s.watchSession(t.Context(), c, uuid.New())
		c.Disconnect()
		time.Sleep(3 * sessionCheck)
		if held.asked != 0 {
			t.Errorf("asked %d times", held.asked)
		}
	})
}
