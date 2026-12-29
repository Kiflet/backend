package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// Texts is what this package needs of the texts the notify module sends
// (notify/app.Texts).
type Texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
	WhenPaused(tell func(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, why string))
	PartsSentSince(ctx context.Context, conn database.Conn, tenantID uuid.UUID, since time.Time) (int64, error)
	CodesSince(ctx context.Context, conn database.Conn, since time.Time) (int64, error)
	RequeueStuck(ctx context.Context) error
	DeleteOld(ctx context.Context, before, reportsBefore time.Time) error
}

// Emails is what it needs of the module's email (notify/app.Emails).
type Emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
	RequeueStuck(ctx context.Context) error
	DeleteOld(ctx context.Context, before time.Time) error
}

// Pushes is what it needs of the module's pushes to drivers' phones
// (notify/app.Pushes).
type Pushes interface {
	CheckReceipts(ctx context.Context) error
	Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
}

// TextAllowances are how many texts each company may send, by its plan.
type TextAllowances struct{ Companies tenancy.Companies }

// TextAllowance is a company's.
func (a TextAllowances) TextAllowance(
	ctx context.Context, conn database.Conn, tenantID uuid.UUID,
) (notifydomain.Allowance, error) {
	t, err := a.Companies.Get(ctx, conn, tenantID)
	if err != nil {
		return notifydomain.Allowance{}, err
	}
	if t.Plan != model.PlanTrial {
		return notifydomain.Allowance{PerHour: model.SMSPerHour}, nil
	}
	trial, _ := model.PlanByCode(model.PlanTrial)
	return notifydomain.Allowance{
		PerHour: model.TrialSMSPerHour, Trial: int64(trial.SMSIncluded), TrialSince: t.CreatedAt,
	}, nil
}

// textsPaused tells a company's office, once a day, that it has sent all the
// texts it may.
func (c *core) textsPaused(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, why string) {
	c.raise(ctx, db.New(tx), tx, newAlert{
		TenantID: tenantID, Type: AlertSMSPaused, Severity: SeverityWarning, Message: why,
		Episode: c.now().In(c.cfg.Location).Format("2006-01-02"),
	})
}

// ForNotify is what the notify module needs of the parts of the app that are
// still in this package, as ForFleet is the fleet module's.
type ForNotify struct{ shipments *ShipmentService }

// ReportByText moves a load on, as a driver texted.
func (f ForNotify) ReportByText(
	ctx context.Context, by identity.Actor, shipmentID uuid.UUID, report notifydomain.DriverText,
) error {
	_, err := f.shipments.ChangeStatus(ctx, by, shipmentID, StatusChange{
		Status: report.Status, Reason: report.Reason(), Note: report.Note, By: model.ActorDriverSMS,
	})
	return err
}
