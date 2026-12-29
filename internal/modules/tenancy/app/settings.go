package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// SettingsChange is a change to a company's settings.
type SettingsChange struct {
	// Expected are the versions it may be made to.
	Expected versions.Expected
	// Apply is given the settings as they are, held so that nobody else
	// changes them meanwhile, and makes them what they become.
	Apply func(*tenancy.Settings)
}

// Settings are the company of whoever asks, for its admins.
func (c *Companies) Settings(ctx context.Context, by identity.Actor) (tenancy.Company, error) {
	if !by.CanManageCompany() {
		return tenancy.Company{}, identity.ErrNotAllowed
	}
	return c.Get(ctx, c.db, by.TenantID)
}

// ChangeSettings changes them, and is the company as it becomes.
func (c *Companies) ChangeSettings(
	ctx context.Context, by identity.Actor, change SettingsChange,
) (tenancy.Company, error) {
	if !by.CanManageCompany() {
		return tenancy.Company{}, identity.ErrNotAllowed
	}
	var out tenancy.Company
	err := c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		was, err := hold(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		if err := change.Expected.Check(was.Version); err != nil {
			return err
		}
		settings := companyOf(was).Settings
		change.Apply(&settings)
		if settings, err = settings.Clean(was.CustomerLanguage); err != nil {
			return err
		}
		now, err := saveSettings(ctx, tx, by.TenantID, settings)
		if err != nil {
			return err
		}
		c.audit.Write(ctx, tx, audit.Entry{
			Action: "settings_updated", EntityType: audit.OnCompany, EntityID: now.ID, OldValue: was, NewValue: now,
		}.By(by))
		out = companyOf(now)
		return nil
	})
	return out, err
}

func saveSettings(ctx context.Context, tx *database.Tx, id uuid.UUID, s tenancy.Settings) (store.Tenant, error) {
	row, err := store.New(tx).UpdateTenantSettings(ctx, store.UpdateTenantSettingsParams{
		ID:                 id,
		Name:               s.Name,
		ContactPhone:       database.OrNull(s.ContactPhone),
		ContactEmail:       database.OrNull(s.ContactEmail),
		RegionCity:         s.RegionCity,
		MaxActivePerDriver: int32(s.MaxActivePerDriver), // at most 50 (Settings.Clean)
		SmsOnCreated:       s.SMSOnCreated,
		SmsOnDispatched:    s.SMSOnDispatched,
		SmsOnArrived:       s.SMSOnArrived,
		SmsOnDelivered:     s.SMSOnDelivered,
		SmsOnCancelled:     s.SMSOnCancelled,
		SmsOnDelayed:       s.SMSOnDelayed,
		SmsDriverOnAssign:  s.SMSDriverOnAssign,
		Tin:                database.OrNull(s.TIN),
		AlertOnDelivery:    s.AlertOnDelivery,
		CustomerLanguage:   s.CustomerLanguage,
	})
	if err != nil {
		return store.Tenant{}, fmt.Errorf("save a company's settings: %w", err)
	}
	return row, nil
}
