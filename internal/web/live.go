package web

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/websocket"
)

// liveWait is how long a live feed waits for its company's updates to come to this
// instance. Without them (RabbitMQ is away) it opens all the same, and misses what
// changes until they do.
const liveWait = 3 * time.Second

// live upgrades to a WebSocket that streams the tenant's updates. The page fetches what
// it shows again once it is open, so whatever changes from then on has to reach it: it
// joins the others first, and opens when its company's updates come here.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	c := websocket.NewClient(s.hub, p.TenantID.String(), p.UserID.String(), p.Role)
	s.hub.Join(c)
	s.awaitUpdates(r.Context(), c.TenantID)
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.hub.Unregister <- c
		return // the upgrader has already answered
	}
	c.Open(conn)
	go s.watchSession(c, p.SessionID) //nolint:gosec // it outlives the request, by hours
}

// awaitUpdates waits for a company's updates to come here, for a while.
func (s *Server) awaitUpdates(ctx context.Context, company string) {
	waiting, cancel := context.WithTimeout(ctx, liveWait)
	defer cancel()
	if err := s.hub.Await(waiting, company); err != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "live feed opened before its updates come", logger.Err(err))
	}
}

// awaitUpdates waits for a company's updates to come here, for a while.
func (s *Server) awaitUpdates(ctx context.Context, company string) {
	waiting, cancel := context.WithTimeout(ctx, liveWait)
	defer cancel()
	if err := s.hub.Await(waiting, company); err != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "live feed opened before its updates come", logger.Err(err))
	}
}

// liveSessionCheck is how often an open live feed checks that the session
// it was opened with still lets its holder in.
const liveSessionCheck = 30 * time.Second

// watchSession closes a live feed whose session has ended: signed out,
// expired, the person deactivated or their company suspended. Otherwise the
// feed would carry on for as long as the browser kept it open.
func (s *Server) watchSession(c *websocket.Client, session uuid.UUID) {
	t := time.NewTicker(liveSessionCheck)
	defer t.Stop()
	for {
		select {
		case <-c.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.Background()), 5*time.Second)
			ok, err := s.sessions.Active(ctx, session)
			cancel()
			if err == nil && !ok {
				c.Disconnect()
				return
			}
		}
	}
}
