package app

import (
	"context"
	"fmt"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// askToConfirm emails someone a link to confirm their address, if they have
// one, in the transaction that set it. why, unless it is empty, comes first in
// the email.
func (a *Access) askToConfirm(ctx context.Context, tx *database.Tx, u identity.Account, why string) error {
	if u.Email == nil {
		return nil
	}
	link, err := a.newLink(ctx, tx, u, linkConfirm)
	if err != nil {
		return err
	}
	var words []string
	if why != "" {
		words = append(words, why)
	}
	a.emails.Queue(ctx, tx, notify.Email{
		TenantID: u.TenantID, To: *u.Email, Name: u.Name, Purpose: notify.EmailVerification,
		Subject: "Confirm your email address",
		Paragraphs: append(words,
			"Please confirm that "+*u.Email+" is your email address. "+
				"Password resets, invoices and receipts are sent here. Open this link within 7 days:",
			link,
			"If you don't know why you got this email, ignore it."),
	})
	return nil
}

// ResendConfirmation sends the caller another link.
func (a *Access) ResendConfirmation(ctx context.Context, by identity.Actor) error {
	u, err := personByID(ctx, a.db, by.TenantID, by.UserID)
	if err != nil {
		return err
	}
	if u.Email == nil {
		return apperror.Invalid("email", "Add an email address to your account first.")
	}
	if u.EmailVerifiedAt != nil {
		return apperror.Conflict("Your email address is already confirmed.")
	}
	tooMany, err := a.sentTooMany(ctx, u, linkConfirm)
	if err != nil {
		return err
	}
	if tooMany {
		return apperror.Limit("We've sent several emails in the last hour. " +
			"Check your inbox and spam folder, or try again later.")
	}
	return a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		return a.askToConfirm(ctx, tx, accountOf(u), "")
	})
}

// ConfirmEmail confirms an address with its link, and is that address. Whoever
// opens it need not be signed in. The link works until it expires, so opening
// it again says the same; it no longer counts once the address has changed.
func (a *Access) ConfirmEmail(ctx context.Context, token string, from identity.ClientInfo) (string, error) {
	l, err := findLink(ctx, a.db, token, linkConfirm)
	if err != nil {
		return "", err
	}
	n, err := store.New(a.db).SetEmailVerified(ctx, store.SetEmailVerifiedParams{
		ID: l.UserID, TenantID: l.TenantID, Email: &l.Email,
	})
	if err != nil {
		return "", fmt.Errorf("confirm an address: %w", err)
	}
	if n > 0 {
		by := identity.Actor{
			UserID: l.UserID, TenantID: l.TenantID, Name: l.FullName, Role: l.Role,
			IP: from.IP, UserAgent: from.UserAgent,
		}
		a.record(ctx, a.db, by, "email_verified", map[string]any{"email": l.Email})
	}
	return l.Email, nil
}
