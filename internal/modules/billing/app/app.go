// Package app is the billing module's use cases, on Postgres: what each company's plan allows
// it (Accounts, Usage), choosing and leaving a plan (Plans), paying for it (Invoices, and
// Ledger for what the providers report), what falls due (Jobs) and what the platform's
// operator does (Operator). Books is what they share: every change to what a company pays
// for or owes goes through it.
package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/alerts"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/live"
)

// What the audit log says that an action was done to.
const (
	onInvoice = "invoice"
	onPayment = "payment"
)

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error
}

// drivers are counted by the identity module (identity/app.Users).
type drivers interface {
	CountDrivers(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (int64, error)
}

// auditLog records who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// emails are sent by the notify module (notify/app.Emails).
type emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
}

// office is told what it should know of (alerts/app.Alerts).
type office interface {
	Raise(ctx context.Context, tx *database.Tx, a alerts.Alert) error
}

// dashboards are told that something changed (live.Updates).
type dashboards interface {
	Send(ctx context.Context, company uuid.UUID, update live.Update)
}

// found is the error of a query for one row: missing when there is none.
func found(err, missing error, doing string) error {
	if none(err) {
		return missing
	}
	return wrap(err, doing)
}

// none says whether err is that a query found nothing.
func none(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// wrap is err, if any, with what was being done.
func wrap(err error, doing string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", doing, err)
	}
	return nil
}

// referenceTaken says whether err is that a payment with its reference is there already.
func referenceTaken(err error) bool {
	const uniqueViolation = "23505"
	refused, ok := errors.AsType[*pgconn.PgError](err)
	return ok && refused.Code == uniqueViolation && refused.ConstraintName == "payments_reference_key"
}
