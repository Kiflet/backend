// Package app is the alerts module's use cases, on Postgres.
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
)

// retention is how long an alert is kept.
const retention = 90 * 24 * time.Hour

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error
}

// deliveries are the proofs that drivers record (proof/app.Proofs).
type deliveries interface {
	// CountHeld is how many of a load's wait for the office.
	CountHeld(ctx context.Context, conn database.Conn, tenantID, load uuid.UUID) (int, error)
}

// texts send SMS (notify/app.Texts).
type texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
}

// emails send email (notify/app.Emails).
type emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
}

// dashboards are those that a company has open (live.Updates).
type dashboards interface {
	Send(ctx context.Context, company uuid.UUID, u live.Update)
}

// Alerts tells a company's office what it should know of, and takes it back once it is
// settled.
type Alerts struct{ Deps }

// Deps are what Alerts needs of the rest of the app.
type Deps struct {
	DB         db
	Deliveries deliveries
	Texts      texts
	Emails     emails
	Dashboards dashboards
	// Product is what the app is called, and Site its address.
	Product string
	Site    string
	// Zone is where the companies are.
	Zone *time.Location
	Now  func() time.Time
}

// New makes Alerts.
func New(d Deps) *Alerts { return &Alerts{d} }

// Raise tells a company's office of something, in the transaction of what calls for it.
// It isn't told again of what is open already, nor of the same episode once that was
// resolved.
func (a *Alerts) Raise(ctx context.Context, tx *database.Tx, alert domain.Alert) error {
	// A timed check raises many companies' alerts in one transaction: each is written,
	// and its people found, as its company's work.
	ctx = database.ForCompany(ctx, alert.TenantID)
	if domain.Ruled(alert.Type) {
		rules, _, err := rulesOf(ctx, tx, alert.TenantID)
		if err != nil {
			return err
		}
		if !rules.Allow(alert.Type) {
			return nil
		}
	}
	id, err := store.New(tx).CreateAlert(ctx, store.CreateAlertParams{
		TenantID: alert.TenantID, ShipmentID: database.OrNull(alert.ShipmentID),
		DriverID: database.OrNull(alert.DriverID), VehicleID: database.OrNull(alert.VehicleID),
		AlertType: alert.Type, Severity: alert.Severity, Message: alert.Message,
		Episode: database.OrNull(alert.Episode),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("raise the alert %s: %w", alert.Type, err)
	}
	if err := a.sendCopies(ctx, tx, alert); err != nil {
		return err
	}
	tx.AfterCommit(func() { a.Dashboards.Send(ctx, alert.TenantID, updateOf(id, alert)) })
	return nil
}

// updateOf is what the dashboards are told of a new alert (api/asyncapi/live.yaml).
func updateOf(id uuid.UUID, a domain.Alert) live.Update {
	load := ""
	if a.ShipmentID != uuid.Nil {
		load = a.ShipmentID.String()
	}
	return live.Update{Kind: live.Alert, Data: map[string]any{
		"id": id.String(), "type": a.Type, "label": domain.Title(a.Type), "severity": a.Severity,
		"message": a.Message, "shipment_id": load,
	}}
}

// sendCopies sends an alert to those of the office who asked for the ones of its type
// by email or by SMS (FR-033 AC-033.4). A text counts against the company's like any
// other.
func (a *Alerts) sendCopies(ctx context.Context, tx *database.Tx, alert domain.Alert) error {
	q := store.New(tx)
	byEmail, err := q.ListEmailCopies(ctx, store.ListEmailCopiesParams{
		TenantID: alert.TenantID, AlertType: alert.Type,
	})
	if err != nil {
		return fmt.Errorf("who has alerts emailed: %w", err)
	}
	subject, paragraphs := alert.Email(a.Product, a.Site)
	for _, to := range byEmail {
		a.Emails.Queue(ctx, tx, notify.Email{
			TenantID: alert.TenantID, To: database.OrZero(to.Email), Name: to.FullName, Purpose: notify.EmailAlert,
			Subject: subject, Paragraphs: paragraphs,
		})
	}
	byText, err := q.ListTextCopies(ctx, store.ListTextCopiesParams{TenantID: alert.TenantID, AlertType: alert.Type})
	if err != nil {
		return fmt.Errorf("who has alerts texted: %w", err)
	}
	for _, phone := range byText {
		a.Texts.Queue(ctx, tx, notify.Text{
			TenantID: alert.TenantID, ShipmentID: alert.ShipmentID, Phone: database.OrZero(phone),
			Body: alert.Text(a.Site), Purpose: notify.OfficeAlert,
		})
	}
	return nil
}

// DriverBack closes the alert that a driver's phone hasn't been heard from, now that it
// has.
func (a *Alerts) DriverBack(ctx context.Context, driverID uuid.UUID) error {
	err := store.New(a.DB).AcknowledgeDriverAlerts(ctx, store.AcknowledgeDriverAlertsParams{
		DriverID: &driverID, AlertType: domain.DriverOffline,
	})
	if err != nil {
		return fmt.Errorf("close the alert about a driver who is back: %w", err)
	}
	return nil
}

// PaperDue tells the office of a paper that runs out. That it was coming gives way to
// that it has come.
func (a *Alerts) PaperDue(ctx context.Context, tx *database.Tx, r fleet.PaperReminder) error {
	alert := domain.PaperDue(r)
	if err := closePapers(ctx, tx, alert); err != nil {
		return err
	}
	return a.Raise(ctx, tx, alert)
}

// PaperRenewed takes back what the office was told of a paper, of a driver's or a
// vehicle's.
func (*Alerts) PaperRenewed(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID, p fleet.Paper, subject uuid.UUID,
) error {
	return closePapers(ctx, conn, domain.About(tenantID, p, subject))
}

// closePapers closes the open alerts about the same paper as alert, but those of its own
// episode.
func closePapers(ctx context.Context, conn database.Conn, alert domain.Alert) error {
	err := store.New(conn).AcknowledgePapersAlerts(ctx, store.AcknowledgePapersAlertsParams{
		TenantID: alert.TenantID, AlertType: alert.Type, DriverID: database.OrNull(alert.DriverID),
		VehicleID: database.OrNull(alert.VehicleID), KeepEpisode: database.OrNull(alert.Episode),
	})
	if err != nil {
		return fmt.Errorf("close the alerts about a paper: %w", err)
	}
	return nil
}

// TextsPaused tells a company's office, once a day, that it has sent all the texts it
// may.
func (a *Alerts) TextsPaused(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, why string) error {
	return a.Raise(ctx, tx, domain.TextsPaused(tenantID, why, a.Now().In(a.Zone)))
}

// DeleteOld deletes every company's alerts past keeping.
func (a *Alerts) DeleteOld(ctx context.Context) error {
	if err := store.New(a.DB).DeleteOldAlerts(ctx, a.Now().Add(-retention)); err != nil {
		return fmt.Errorf("old alerts: %w", err)
	}
	return nil
}
