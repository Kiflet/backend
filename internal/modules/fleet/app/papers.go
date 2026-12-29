package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// people finds a company's people (identity/app.Users).
type people interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
}

// companies finds a company (tenancy.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// texts sends a driver a text (notify's).
type texts interface {
	TextDriver(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, phone, body string)
}

// Papers reminds people of the papers that run out (FR-031, FR-032).
type Papers struct {
	db        *database.Pool
	audit     auditLog
	alerts    alerts
	people    people
	companies companies
	texts     texts
	today     func() time.Time
}

// PapersDeps are what Papers needs of the rest of the app.
type PapersDeps struct {
	DB        *database.Pool
	Audit     auditLog
	Alerts    alerts
	People    people
	Companies companies
	Texts     texts
	// Today is the time where the companies are.
	Today func() time.Time
}

// NewPapers makes it.
func NewPapers(d PapersDeps) *Papers {
	return &Papers{
		db: d.DB, audit: d.Audit, alerts: d.Alerts, people: d.People, companies: d.Companies, texts: d.Texts,
		today: d.Today,
	}
}

// Check tells every company of its papers that run out within
// domain.PapersNotice, and again once they have. It is told once of each, and
// renewing the paper takes it back. The scheduler runs it.
func (p *Papers) Check(ctx context.Context) error {
	today := p.today()
	due, err := store.New(p.db).ListPapersDue(ctx, dayOf(today.Add(domain.PapersNotice)))
	if err != nil {
		return fmt.Errorf("list the papers due: %w", err)
	}
	for _, d := range due {
		r := fleet.PaperReminder{
			TenantID: d.TenantID, Paper: domain.Paper(d.Kind), SubjectID: d.SubjectID,
			Reminder: domain.Remind(domain.Paper(d.Kind), d.Name, valueOf(d.DueOn), today),
		}
		err := p.db.InTx(database.ForCompany(ctx, d.TenantID), func(ctx context.Context, tx *database.Tx) error {
			return p.alerts.PaperDue(ctx, tx, r)
		})
		if err != nil {
			return fmt.Errorf("remind a company of a paper: %w", err)
		}
	}
	return nil
}

// dayOf is t's date as Postgres is given one.
func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
