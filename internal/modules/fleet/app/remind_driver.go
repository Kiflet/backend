package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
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
		who, err := p.people.Account(ctx, tx, by.TenantID, driverID)
		if err != nil {
			return err
		}
		if !who.IsDriver() || !who.Active {
			return fleet.ErrNoDriver
		}
		driver, err := p.fleet.Driver(ctx, tx, by.TenantID, driverID)
		if err != nil {
			return err
		}
		state := domain.StateOn(driver.LicenceUntil, p.today())
		if !state.Urgent() {
			return apperror.Conflict(who.Name + "'s licence isn't due for renewal.")
		}
		if who.Phone == nil {
			return apperror.Conflict(who.Name + " has no phone number to text.")
		}
		company, err := p.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		until := domain.FormatDay(driver.LicenceUntil)
		p.texts.Queue(ctx, tx, notify.Text{
			TenantID: by.TenantID, Phone: *who.Phone, Purpose: notify.DriverMessage,
			Body: renewalText(company.Name, state, until),
		})
		p.audit.Write(ctx, tx, audit.Entry{
			Action: "licence_reminder_sent", EntityType: audit.OnPerson, EntityID: driverID,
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
