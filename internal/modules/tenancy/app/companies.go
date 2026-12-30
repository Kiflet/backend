// Package app is the tenancy module's use cases, on Postgres, each in a file
// of its own.
package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// auditLog records who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// db is where the companies are (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// Companies are the companies.
type Companies struct {
	db    db
	audit auditLog
}

// CompaniesDeps are what Companies need.
type CompaniesDeps struct {
	DB    db
	Audit auditLog
}

// NewCompanies makes Companies.
func NewCompanies(d CompaniesDeps) *Companies { return &Companies{db: d.DB, audit: d.Audit} }

// Get is a company, read on conn to see what its transaction has written.
func (c *Companies) Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error) {
	row, err := store.New(conn).GetTenantByID(ctx, id)
	if err != nil {
		return tenancy.Company{}, notThere(err)
	}
	return companyOf(row), nil
}

// Names are companies' names by ID, for the platform's operator only, which
// the caller checks. One that was deleted is missing.
func (c *Companies) Names(ctx context.Context, conn database.Conn, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	if len(ids) == 0 {
		return map[uuid.UUID]string{}, nil
	}
	rows, err := store.New(conn).TenantNamesByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read companies' names: %w", err)
	}
	out := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}

// Hold is a company, held until tx ends, so that no other change to what it has set, or to
// how much it uses, comes between reading it and writing it.
func (*Companies) Hold(ctx context.Context, tx *database.Tx, id uuid.UUID) (tenancy.Company, error) {
	row, err := hold(ctx, tx, id)
	if err != nil {
		return tenancy.Company{}, err
	}
	return companyOf(row), nil
}

// hold is a company about to be changed, held until the transaction ends.
func hold(ctx context.Context, tx *database.Tx, id uuid.UUID) (store.Tenant, error) {
	row, err := store.New(tx).GetTenantForUpdate(ctx, id)
	return row, notThere(err)
}

// notThere is err, or that there is no such company.
func notThere(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return tenancy.ErrNoCompany
	}
	if err != nil {
		return fmt.Errorf("read a company: %w", err)
	}
	return nil
}

// companyOf is a stored company as the rest of the app knows it.
func companyOf(t store.Tenant) tenancy.Company {
	return tenancy.Company{
		ID: t.ID, Version: t.Version, Active: t.IsActive, CreatedAt: t.CreatedAt, Plan: t.Plan,
		Settings: tenancy.Settings{
			Name:               t.Name,
			TIN:                database.OrZero(t.Tin),
			ContactPhone:       database.OrZero(t.ContactPhone),
			ContactEmail:       database.OrZero(t.ContactEmail),
			RegionCity:         t.RegionCity,
			MaxActivePerDriver: int(t.MaxActivePerDriver),
			SMSOnCreated:       t.SmsOnCreated,
			SMSOnDispatched:    t.SmsOnDispatched,
			SMSOnArrived:       t.SmsOnArrived,
			SMSOnDelivered:     t.SmsOnDelivered,
			SMSOnCancelled:     t.SmsOnCancelled,
			SMSOnDelayed:       t.SmsOnDelayed,
			SMSDriverOnAssign:  t.SmsDriverOnAssign,
			AlertOnDelivery:    t.AlertOnDelivery,
			CustomerLanguage:   t.CustomerLanguage,
		},
	}
}
