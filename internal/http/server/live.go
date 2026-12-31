package server

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/websocket"
)

const (
	// liveWait is how long a live feed waits for its company's updates to come to this
	// instance. Without them (RabbitMQ is away) it opens all the same, and misses what
	// changes until they do.
	liveWait = 3 * time.Second
	// sessionCheck is how often an open live feed checks that the session
	// it was opened with still lets its holder in, and sessionWait how long
	// that may take.
	sessionCheck = 30 * time.Second
	sessionWait  = 5 * time.Second
)

// live upgrades to a WebSocket that streams the tenant's updates. The page fetches what
// it shows again once it is open, so whatever changes from then on has to reach it: it
// joins the others first, and opens when its company's updates come here.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	company := p.TenantID.String()
	c := websocket.NewClient(s.Hub, company, p.UserID.String(), p.Role)
	s.Hub.Join(c)
	s.awaitUpdates(r.Context(), company)
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.Hub.Leave(c)
		return // the upgrader has already answered
	}
	c.Open(conn)
	// It outlives the request, by hours.
	go s.watchSession(context.WithoutCancel(r.Context()), c, p.SessionID)
}

// awaitUpdates waits for a company's updates to come here, for a while.
func (s *Server) awaitUpdates(ctx context.Context, company string) {
	waiting, cancel := context.WithTimeout(ctx, liveWait)
	defer cancel()
	if err := s.Hub.Await(waiting, company); err != nil && ctx.Err() == nil {
		s.Log.WarnContext(ctx, "live feed opened before its updates come", logger.Err(err))
	}
}

// watchSession closes a live feed whose session has ended: signed out,
// expired, the person deactivated or their company suspended. Otherwise the
// feed would carry on for as long as the browser kept it open.
func (s *Server) watchSession(ctx context.Context, c *websocket.Client, session uuid.UUID) {
	t := time.NewTicker(sessionCheck)
	defer t.Stop()
	for {
		select {
		case <-c.Done():
			return
		case <-t.C:
			if s.ended(ctx, session) {
				c.Disconnect()
				return
			}
		}
	}
}

// ended says whether a session has. One that can't be read hasn't, for all we know.
func (s *Server) ended(ctx context.Context, session uuid.UUID) bool {
	ctx, cancel := context.WithTimeout(database.ForEveryCompany(ctx), sessionWait)
	defer cancel()
	active, err := s.Sessions.Active(ctx, session)
	if err != nil {
		s.Log.WarnContext(ctx, "live feed: is its session still good", logger.Err(err))
		return false
	}
	return !active
}
