package app

import (
	"context"
	"fmt"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
)

// Invite adds someone to the office, with a password to sign in with once. It
// is texted to them if they have a phone, and an email address is sent a link
// to confirm it.
func (t *Team) Invite(ctx context.Context, by identity.Actor, d domain.Details) (identity.Added, error) {
	if !by.CanManageCompany() {
		return identity.Added{}, identity.ErrNotAllowed
	}
	contact, err := d.CheckStaff("")
	if err != nil {
		return identity.Added{}, err
	}
	var added identity.Added
	err = t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := t.standing.RequireWritable(ctx, tx, by.TenantID); err != nil {
			return err
		}
		company, err := t.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		added, err = t.accounts.Open(ctx, tx, identity.NewAccount{
			Contact: contact, TenantID: by.TenantID, Role: d.Role,
		})
		if err != nil {
			return err
		}
		added.Texted = added.Phone != nil
		if added.Texted {
			t.texts.Queue(ctx, tx, notify.Text{
				TenantID: by.TenantID, Phone: *added.Phone, Purpose: notify.Credential,
				Body: fmt.Sprintf(
					"%s: your dashboard account is ready. Sign in at %s/login as %s with temporary password %s.",
					company.Name, t.names.Site, contact.SignInAs(), added.Value),
			})
		}
		if err := t.access.askToConfirm(ctx, tx, added.Account, t.welcome(by.Name, company.Name, added)); err != nil {
			return err
		}
		t.audit.Write(ctx, tx, audit.Entry{
			Action: "staff_created", EntityType: audit.OnPerson, EntityID: added.ID,
			NewValue: map[string]string{"name": added.Name, "role": added.Role},
		}.By(by))
		return nil
	})
	if err != nil {
		return identity.Added{}, err
	}
	return added, nil
}

// welcome is what the email to someone who was added says first.
func (t *Team) welcome(admin, company string, added identity.Added) string {
	how := admin + " will give you a temporary password for your first sign-in."
	if added.Texted {
		how = "We've texted a temporary password for your first sign-in to your phone."
	}
	return fmt.Sprintf("%s added you to %s on %s. Sign in at %s/login with this email address. %s",
		admin, company, t.names.App, t.names.Site, how)
}
