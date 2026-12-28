package web

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/websocket"
)

// live upgrades to a WebSocket that streams the tenant's updates.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // the upgrader has already answered
	}
	c := websocket.NewClient(s.hub, conn, p.TenantID.String(), p.UserID.String(), p.Role)
	s.hub.Register <- c
	go c.WritePump()
	go c.ReadPump()
	go s.watchSession(c, p.SessionID)
}

// liveSessionCheck is how often an open live feed checks that the session
// it was opened with still lets its holder in.
const liveSessionCheck = 30 * time.Second

// watchSession closes a live feed whose session has ended: signed out,
// expired, the person deactivated or their company suspended. Otherwise the
// feed would carry on for as long as the browser kept it open.
func (s *Server) watchSession(c *websocket.Client, session pgtype.UUID) {
	t := time.NewTicker(liveSessionCheck)
	defer t.Stop()
	for {
		select {
		case <-c.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.Background()), 5*time.Second)
			ok, err := s.svc.Auth.SessionActive(ctx, session)
			cancel()
			if err == nil && !ok {
				c.Disconnect()
				return
			}
		}
	}
}
