// Package app is the identity module's use cases, on Postgres. Access is how
// people prove who they are, Sessions how they stay signed in, and Codes what
// is sent to a phone to prove whose it is.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database"
)

const (
	// A driver stays signed in while they use the app: days into a trip
	// without signal, they must not come back to a sign-in screen.
	driverSessionTTL = 30 * 24 * time.Hour
	// The dashboard's sessions end after eight hours without use, or last
	// thirty days for someone who asked to be remembered.
	idleTimeout = 8 * time.Hour
	rememberTTL = 30 * 24 * time.Hour
	// touchEvery is how often a session in use is written down as used.
	touchEvery = time.Minute
)

// How much is kept of what a phone or a browser says it is.
const (
	maxDeviceID  = 100
	maxUserAgent = 300
)

// Sessions are who is signed in, and where.
type Sessions struct {
	db           database.Conn
	now          func() time.Time
	supportEmail string
	log          *slog.Logger
}

// SessionsDeps are what Sessions need.
type SessionsDeps struct {
	DB  database.Conn
	Now func() time.Time
	// SupportEmail is where a suspended company's people are told to write.
	SupportEmail string
	Log          *slog.Logger
}

// NewSessions makes Sessions.
func NewSessions(d SessionsDeps) *Sessions {
	return &Sessions{db: d.DB, now: d.Now, supportEmail: d.SupportEmail, log: d.Log}
}

// Start signs someone in who has proved who they are, in the transaction of
// conn if it has one.
func (s *Sessions) Start(ctx context.Context, conn database.Conn, n identity.NewSession) (*identity.SignedIn, error) {
	token := newToken()
	row, err := store.New(conn).CreateSession(ctx, store.CreateSessionParams{
		UserID:           n.UserID,
		TenantID:         n.TenantID,
		RefreshTokenHash: HashToken(token),
		DeviceID:         database.OrNull(cut(n.From.DeviceID, maxDeviceID)),
		UserAgent:        database.OrNull(cut(n.From.UserAgent, maxUserAgent)),
		IpAddress:        database.OrNull(n.From.IP),
		ExpiresAt:        s.now().Add(lasts(n.Kind, n.Remember)),
		Kind:             string(n.Kind),
		Remember:         n.Remember,
	})
	if err != nil {
		return nil, fmt.Errorf("start a session: %w", err)
	}
	who, err := s.authenticate(ctx, conn, token, n.Kind)
	if err != nil {
		return nil, err
	}
	return &identity.SignedIn{Token: token, ExpiresAt: row.ExpiresAt, Principal: who}, nil
}

// lasts is how long a session goes on from its last use.
func lasts(kind identity.SessionKind, remember bool) time.Duration {
	switch {
	case kind == identity.SessionAPI:
		return driverSessionTTL
	case remember:
		return rememberTTL
	default:
		return idleTimeout
	}
}

// Active says whether a session still lets its holder in: not signed out or
// expired, the person active, and their company not suspended. What stays open
// asks it now and then, like the dashboard's live updates.
func (s *Sessions) Active(ctx context.Context, id uuid.UUID) (bool, error) {
	ok, err := store.New(s.db).SessionStillValid(ctx, id)
	if err != nil {
		return false, fmt.Errorf("check a session: %w", err)
	}
	return ok, nil
}

// List is where someone is signed in, the last used first.
func (s *Sessions) List(ctx context.Context, userID uuid.UUID) ([]identity.Session, error) {
	rows, err := store.New(s.db).ListActiveSessionsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list a person's sessions: %w", err)
	}
	out := make([]identity.Session, len(rows))
	for i, r := range rows {
		out[i] = identity.Session{
			ID: r.ID, UserAgent: database.OrZero(r.UserAgent), IP: database.OrZero(r.IpAddress),
			CreatedAt: r.CreatedAt, LastSeen: r.LastSeenAt,
		}
	}
	return out, nil
}

// End ends one of a person's sessions; the ID of somebody else's does nothing.
func (s *Sessions) End(ctx context.Context, userID, id uuid.UUID) error {
	err := store.New(s.db).RevokeSessionByUser(ctx, store.RevokeSessionByUserParams{ID: id, UserID: userID})
	if err != nil {
		return fmt.Errorf("end a session: %w", err)
	}
	return nil
}

// EndAll signs a person out everywhere.
func (s *Sessions) EndAll(ctx context.Context, conn database.Conn, userID uuid.UUID) error {
	if err := store.New(conn).RevokeAllUserSessions(ctx, userID); err != nil {
		return fmt.Errorf("end a person's sessions: %w", err)
	}
	return nil
}

// EndOthers signs a person out everywhere but in one session.
func (s *Sessions) EndOthers(ctx context.Context, userID, keep uuid.UUID) error {
	return endOthers(ctx, s.db, userID, keep)
}

func endOthers(ctx context.Context, conn database.Conn, userID, keep uuid.UUID) error {
	err := store.New(conn).RevokeOtherUserSessions(ctx, store.RevokeOtherUserSessionsParams{UserID: userID, ID: keep})
	if err != nil {
		return fmt.Errorf("end a person's other sessions: %w", err)
	}
	return nil
}

// DeleteExpired removes sessions a week after they ended.
func (s *Sessions) DeleteExpired(ctx context.Context) error {
	return store.New(s.db).DeleteExpiredSessions(ctx)
}

// cut is at most the first n characters of s.
func cut(s string, n int) string {
	if letters := []rune(s); len(letters) > n {
		return string(letters[:n])
	}
	return s
}
