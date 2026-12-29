package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// GiveTemporary gives one of the company's people a PIN (a driver) or a
// password to sign in with once, before choosing their own. They are signed
// out everywhere. It is texted to them if they have a phone, and returned for
// the administrator to pass on: it isn't shown again.
func (a *Access) GiveTemporary(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Temporary, error) {
	var out identity.Temporary
	if id == by.UserID {
		return out, apperror.Invalid("", "Change your own password from your account page.")
	}
	u, err := personByID(ctx, a.db, by.TenantID, id)
	if err != nil {
		return out, err
	}
	driver := identity.IsDriver(u)
	if driver && !by.CanManageFleet() || !driver && !by.CanManageCompany() {
		return out, identity.ErrNotAllowed
	}
	if u.AnonymisedAt != nil {
		return out, identity.ErrAnonymised
	}
	company, err := a.companies.Get(ctx, a.db, by.TenantID)
	if err != nil {
		return out, err
	}
	give, what := givePassword, "dashboard password"
	if driver {
		give, what = givePIN, "driver app PIN"
	}
	err = a.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if out.Value, err = give(ctx, tx, id); err != nil {
			return err
		}
		if err := a.sessions.EndAll(ctx, tx, id); err != nil {
			return err
		}
		if u.Phone != nil {
			a.texts.Queue(ctx, tx, notify.Text{
				TenantID: by.TenantID, Phone: *u.Phone, Purpose: notify.Credential,
				Body: fmt.Sprintf("%s: your temporary %s is %s. You'll choose a new one when you sign in.",
					company.Name, what, out.Value),
			})
			out.Texted = true
		}
		a.audit.Write(ctx, tx, audit.Entry{
			Action: "credential_reset", EntityType: audit.OnPerson, EntityID: id,
		}.By(by))
		return nil
	})
	if err != nil {
		return identity.Temporary{}, err
	}
	return out, nil
}

func givePassword(ctx context.Context, conn database.Conn, id uuid.UUID) (string, error) {
	password := TemporaryPassword()
	h, err := hashPassword(password)
	if err != nil {
		return "", err
	}
	return password, setPassword(ctx, conn, id, h, true)
}

func givePIN(ctx context.Context, conn database.Conn, id uuid.UUID) (string, error) {
	pin := TemporaryPIN()
	h, err := hashPIN(pin)
	if err != nil {
		return "", err
	}
	return pin, setPIN(ctx, conn, id, h, true)
}
