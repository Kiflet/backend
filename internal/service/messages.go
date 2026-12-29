package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/notify"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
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
type TextAllowances struct{ Companies Companies }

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
