package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// linksPerHour is how many links of one kind a person is sent.
const linksPerHour = 3

// linkKind is what a link in an email is for.
type linkKind struct {
	// purpose is what it is kept as, and page what it opens.
	purpose, page string
	works         time.Duration
}

var (
	linkNewPassword = linkKind{purpose: "password_reset", page: "/reset/", works: time.Hour}
	linkConfirm     = linkKind{purpose: "email_verify", page: "/verify-email/", works: 7 * 24 * time.Hour}
)

// newLink is the address of a new link for u, sent to their email address.
func (a *Access) newLink(
	ctx context.Context, conn database.Conn, u identity.Account, kind linkKind,
) (string, error) {
	token := newToken()
	err := store.New(conn).CreateEmailToken(ctx, store.CreateEmailTokenParams{
		TenantID: u.TenantID, UserID: u.ID, Purpose: kind.purpose, Email: *u.Email,
		TokenHash: HashToken(token), ExpiresAt: a.now().Add(kind.works),
	})
	if err != nil {
		return "", fmt.Errorf("keep a link: %w", err)
	}
	return a.names.Site + kind.page + token, nil
}

// sentTooMany says whether u was sent as many links of a kind as an hour allows.
func (a *Access) sentTooMany(ctx context.Context, u store.User, kind linkKind) (bool, error) {
	n, err := store.New(a.db).CountEmailTokensSince(ctx, store.CountEmailTokensSinceParams{
		TenantID: u.TenantID, UserID: u.ID, Purpose: kind.purpose, CreatedAt: a.now().Add(-time.Hour),
	})
	if err != nil {
		return false, fmt.Errorf("count a person's links: %w", err)
	}
	return n >= linksPerHour, nil
}

// findLink is the link that a token stands for, held until conn's transaction
// ends if it has one. It counts only while it goes to its person's current
// address, and drivers have none to reset by. Whether their company is active
// is for the caller to ask.
func findLink(ctx context.Context, conn database.Conn, token string, kind linkKind) (store.GetEmailTokenRow, error) {
	l, err := store.New(conn).GetEmailToken(ctx, store.GetEmailTokenParams{
		TokenHash: HashToken(token), Purpose: kind.purpose,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return l, identity.ErrLinkExpired
	}
	if err != nil {
		return l, fmt.Errorf("find a link: %w", err)
	}
	if !l.IsActive || l.Role == domain.RoleDriver || l.CurrentEmail == nil || *l.CurrentEmail != l.Email {
		return l, identity.ErrLinkExpired
	}
	return l, nil
}

// DeleteOldLinks removes the links made before a time.
func (a *Access) DeleteOldLinks(ctx context.Context, before time.Time) error {
	return store.New(a.db).DeleteOldEmailTokens(ctx, before)
}

// DeleteOldSignUps removes the sign-ups that expired before a time.
func (a *Access) DeleteOldSignUps(ctx context.Context, before time.Time) error {
	return store.New(a.db).DeleteExpiredPendingSignups(ctx, before)
}
