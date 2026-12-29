package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Authenticate is whose session a token opens, on every request. It refuses
// one that has ended or gone unused, and someone whose account was deactivated
// or whose company is suspended; a session in use goes on for longer.
func (s *Sessions) Authenticate(
	ctx context.Context, token string, kind identity.SessionKind,
) (*identity.Principal, error) {
	return s.authenticate(ctx, s.db, token, kind)
}

func (s *Sessions) authenticate(
	ctx context.Context, conn database.Conn, token string, kind identity.SessionKind,
) (*identity.Principal, error) {
	if token == "" {
		return nil, identity.ErrSessionEnded
	}
	q := store.New(conn)
	row, err := q.GetSessionPrincipal(ctx, store.GetSessionPrincipalParams{
		RefreshTokenHash: HashToken(token), Kind: string(kind),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, identity.ErrSessionEnded
	}
	if err != nil {
		return nil, fmt.Errorf("read a session: %w", err)
	}
	if !row.UserActive {
		s.logged(ctx, "end a deactivated person's sessions", q.RevokeAllUserSessions(ctx, row.UserID))
		return nil, identity.ErrDeactivated
	}
	if !row.TenantActive && row.Role != domain.RolePlatformAdmin {
		return nil, identity.Suspended(s.supportEmail)
	}
	now := s.now()
	unused := now.Sub(database.OrZero(row.LastSeenAt))
	if kind == identity.SessionWeb && !row.Remember && row.LastSeenAt != nil && unused > idleTimeout {
		s.logged(ctx, "end an unused session", q.RevokeSession(ctx, row.SessionID))
		return nil, identity.ErrSessionIdle
	}
	if unused > touchEvery {
		until := now.Add(lasts(kind, row.Remember))
		if kind == identity.SessionWeb && row.Remember {
			until = row.ExpiresAt // thirty days from signing in, however much it is used
		}
		s.logged(ctx, "note that a session is in use",
			q.TouchSession(ctx, store.TouchSessionParams{ID: row.SessionID, ExpiresAt: until}))
	}
	return principalOf(row), nil
}

// logged says that something went wrong that doesn't change the answer: the
// next request tries it again.
func (s *Sessions) logged(ctx context.Context, what string, err error) {
	if err != nil {
		s.log.WarnContext(ctx, "a session's upkeep failed", slog.String("what", what), logger.Err(err))
	}
}

func principalOf(r store.GetSessionPrincipalRow) *identity.Principal {
	return &identity.Principal{
		SessionID:            r.SessionID,
		UserID:               r.UserID,
		TenantID:             r.TenantID,
		Role:                 r.Role,
		Name:                 r.FullName,
		Phone:                database.OrZero(r.Phone),
		Email:                database.OrZero(r.Email),
		TenantName:           r.TenantName,
		TenantPlan:           r.TenantPlan,
		TrialEnds:            r.TrialEndsAt,
		SubscriptionEnds:     database.OrNull(r.SubscriptionEndsAt),
		DebtNumber:           r.DebtNumber,
		DebtDue:              database.OrNull(r.DebtDueAt),
		MustChangeCredential: r.PasswordResetRequired,
		EmailVerified:        r.EmailVerified,
	}
}
