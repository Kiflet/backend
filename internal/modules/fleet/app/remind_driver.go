package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// RemindDriver texts a driver whose licence runs out soon, or has, to renew
// it.
func (p *Papers) RemindDriver(ctx context.Context, by identity.Actor, driverID uuid.UUID) error {
	if !by.CanManageFleet() {
		return identity.ErrNotAllowed
	}
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		driver, err := p.people.Get(ctx, tx, by.TenantID, driverID)
		if err != nil {
			return err
		}
		if !identity.IsDriver(driver) || !driver.IsActive {
			return fleet.ErrNoDriver
		}
		state := domain.StateOn(driver.LicenceExpiresOn, p.today())
		if !state.Urgent() {
			return apperror.Conflict(driver.FullName + "'s licence isn't due for renewal.")
		}
		if driver.Phone == nil {
			return apperror.Conflict(driver.FullName + " has no phone number to text.")
		}
		company, err := p.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		until := domain.FormatDay(driver.LicenceExpiresOn)
		p.texts.TextDriver(ctx, tx, by.TenantID, *driver.Phone, renewalText(company.Name, state, until))
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "licence_reminder_sent", EntityType: "user", EntityID: driverID,
			NewValue: map[string]string{"expires": until},
		}.By(by))
		return nil
	})
}

func renewalText(company string, state domain.PaperState, until string) string {
	runs := "runs out on"
	if state == domain.PaperLapsed {
		runs = "ran out on"
	}
	return fmt.Sprintf("%s: your driving licence %s %s. Please renew it and show the office the new one.",
		company, runs, until)
}
