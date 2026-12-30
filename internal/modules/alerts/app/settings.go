package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// companies are the companies (tenancy/app.Companies).
type companies interface {
	Hold(ctx context.Context, tx *database.Tx, id uuid.UUID) (tenancy.Company, error)
}

// auditLog records who did what (audit.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// Settings are when a company is alerted, and who of its office gets a copy.
type Settings struct {
	db        db
	companies companies
	audit     auditLog
}

// NewSettings makes Settings.
func NewSettings(conn db, c companies, log auditLog) *Settings {
	return &Settings{db: conn, companies: c, audit: log}
}

// Rules are a company's, and their version.
func (s *Settings) Rules(ctx context.Context, tenantID uuid.UUID) (domain.Rules, int32, error) {
	return rulesOf(ctx, s.db, tenantID)
}

// rulesOf are a company's rules and their version, which is 0 for one that never changed
// them.
func rulesOf(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (domain.Rules, int32, error) {
	r, err := store.New(conn).GetAlertRules(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultRules, 0, nil
	}
	if err != nil {
		return domain.Rules{}, 0, fmt.Errorf("a company's alert rules: %w", err)
	}
	return domain.Rules{
		ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: int(r.LateMinutes),
		OfflineOn: r.OfflineOn, OfflineMinutes: int(r.OfflineMinutes),
		StopOn: r.StopOn, StopMinutes: int(r.StopMinutes), RouteOn: r.RouteOn, RouteKm: int(r.RouteKm),
	}, r.Version, nil
}

// SetRules changes a company's rules, if they are at a version that is expected.
func (s *Settings) SetRules(
	ctx context.Context, by identity.Actor, expected versions.Expected, to domain.Rules,
) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	if err := to.Check(); err != nil {
		return err
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		// The company is held, since one that never changed its rules has none to hold.
		if _, err := s.companies.Hold(ctx, tx, by.TenantID); err != nil {
			return err
		}
		was, version, err := rulesOf(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		if err := expected.Check(version); err != nil {
			return err
		}
		if err := saveRules(ctx, tx, by, to); err != nil {
			return err
		}
		s.audit.Write(ctx, tx, audit.Entry{
			Action: "alert_rules_changed", EntityType: audit.OnCompany, EntityID: by.TenantID,
			OldValue: was, NewValue: to,
		}.By(by))
		return nil
	})
}

func saveRules(ctx context.Context, tx *database.Tx, by identity.Actor, r domain.Rules) error {
	// Rules.Check has the limits.
	err := store.New(tx).UpsertAlertRules(ctx, store.UpsertAlertRulesParams{
		TenantID: by.TenantID, ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: int32(r.LateMinutes),
		OfflineOn: r.OfflineOn, OfflineMinutes: int32(r.OfflineMinutes), StopOn: r.StopOn,
		StopMinutes: int32(r.StopMinutes), RouteOn: r.RouteOn, RouteKm: int32(r.RouteKm),
		UpdatedBy: database.OrNull(by.UserID),
	})
	if err != nil {
		return fmt.Errorf("save a company's alert rules: %w", err)
	}
	return nil
}

// Recipients are a company's office, and which alerts each gets a copy of.
func (s *Settings) Recipients(ctx context.Context, tenantID uuid.UUID) ([]domain.Recipient, error) {
	rows, err := store.New(s.db).ListRecipients(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("who gets alerts: %w", err)
	}
	out := make([]domain.Recipient, len(rows))
	for i, r := range rows {
		out[i] = domain.Recipient{
			ID: r.ID, Name: r.FullName, Role: r.Role,
			Email: domain.ChoiceOf(r.AlertEmails), Texts: domain.ChoiceOf(r.AlertSms),
			EmailConfirmed: r.EmailConfirmed, HasPhone: r.HasPhone,
		}
	}
	return out, nil
}

// SetRecipients sets which alerts these people get copies of. Anyone else is left as they
// are.
func (s *Settings) SetRecipients(ctx context.Context, by identity.Actor, changes []domain.RecipientChange) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	return s.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		changed := make(map[string]any, len(changes))
		for _, c := range changes {
			name, now, err := setRecipient(ctx, tx, by.TenantID, c)
			if err != nil {
				return err
			}
			changed[name] = now
		}
		s.audit.Write(ctx, tx, audit.Entry{
			Action: "alert_recipients_changed", EntityType: audit.OnCompany, EntityID: by.TenantID, NewValue: changed,
		}.By(by))
		return nil
	})
}

// setRecipient changes one of them, and is their name and what they get now, for the log.
func setRecipient(
	ctx context.Context, tx *database.Tx, tenantID uuid.UUID, c domain.RecipientChange,
) (name string, now map[string]string, err error) {
	q := store.New(tx)
	who, err := q.GetRecipient(ctx, store.GetRecipientParams{ID: c.ID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, apperror.NotFound("Person not found.")
	}
	if err != nil {
		return "", nil, fmt.Errorf("find who gets alerts: %w", err)
	}
	emailed, err := domain.TypesOf(c.Email, who.AlertEmails)
	if err != nil {
		return "", nil, err
	}
	texted, err := domain.TypesOf(c.Texts, who.AlertSms)
	if err != nil {
		return "", nil, err
	}
	if len(texted) > 0 && !who.HasPhone {
		return "", nil, apperror.Invalid("texts",
			who.FullName+" has no phone number for texts. Add one on the Team page first.")
	}
	err = q.SetCopies(ctx, store.SetCopiesParams{
		ID: who.ID, TenantID: tenantID, AlertEmails: emailed, AlertSms: texted,
	})
	if err != nil {
		return "", nil, fmt.Errorf("set who gets alerts: %w", err)
	}
	return who.FullName, map[string]string{
		"email": domain.ChoiceOf(emailed), "sms": domain.ChoiceOf(texted),
	}, nil
}

// Emailed are the types of alerts that are emailed to whoever asks.
func (s *Settings) Emailed(ctx context.Context, by identity.Actor) ([]string, error) {
	who, err := store.New(s.db).GetRecipient(ctx, store.GetRecipientParams{ID: by.UserID, TenantID: by.TenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, identity.ErrNoUser
	}
	if err != nil {
		return nil, fmt.Errorf("the alerts emailed to a person: %w", err)
	}
	return who.AlertEmails, nil
}

// SetEmailed chooses which ones are, and is what was chosen: a type that there isn't is
// passed over.
func (s *Settings) SetEmailed(ctx context.Context, by identity.Actor, types []string) ([]string, error) {
	if by.IsDriver() || by.IsPlatformAdmin() {
		return nil, identity.ErrNotAllowed
	}
	types = domain.Known(types)
	err := store.New(s.db).SetEmailCopies(ctx, store.SetEmailCopiesParams{
		ID: by.UserID, TenantID: by.TenantID, AlertTypes: types,
	})
	if err != nil {
		return nil, fmt.Errorf("choose the alerts emailed to a person: %w", err)
	}
	return types, nil
}
