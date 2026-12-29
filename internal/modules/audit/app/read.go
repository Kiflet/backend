package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
)

// pageLength is how many actions one page has.
const pageLength = 50

// people finds who is named in a log (identity/app.Users).
type people interface {
	// People are a company's own, by ID; one of another company, or deleted
	// since, is missing.
	People(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]identity.Person, error)
	// Names are people's names, whatever their company.
	Names(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
}

// companies finds which companies are named in a log (tenancy/app.Companies).
type companies interface {
	Names(ctx context.Context, conn database.Conn, ids []uuid.UUID) (map[uuid.UUID]string, error)
}

// Reader reads the log.
type Reader struct {
	db        database.Conn
	people    people
	companies companies
}

// ReaderDeps are what a Reader needs.
type ReaderDeps struct {
	DB        database.Conn
	People    people
	Companies companies
}

// NewReader makes a Reader.
func NewReader(d ReaderDeps) *Reader {
	return &Reader{db: d.DB, people: d.People, companies: d.Companies}
}

// CompanyPage is a page of a company's log.
type CompanyPage struct {
	// Records are the newest first.
	Records []audit.Record
	// People are those of the company that the records name.
	People map[uuid.UUID]identity.Person
	// Next is where the page after this one starts, nil after the last.
	Next *audit.Place
}

// Company is a page of the log of the reader's own company, for its admins.
func (r *Reader) Company(ctx context.Context, by identity.Actor, after audit.Place) (CompanyPage, error) {
	if !by.CanManageCompany() {
		return CompanyPage{}, identity.ErrNotAllowed
	}
	rows, err := store.New(r.db).ListAuditLogsAfter(ctx, store.ListAuditLogsAfterParams{
		TenantID: &by.TenantID, At: database.OrNull(after.At), ID: database.OrNull(after.ID), MaxRows: pageLength + 1,
	})
	if err != nil {
		return CompanyPage{}, fmt.Errorf("read a company's audit log: %w", err)
	}
	var out CompanyPage
	out.Records, out.Next = pageOf(rows)
	out.People, err = r.people.People(ctx, by.TenantID, namedIn(out.Records))
	if err != nil {
		return CompanyPage{}, fmt.Errorf("find the people in an audit log: %w", err)
	}
	return out, nil
}

// OperatorPage is a page of every company's log.
type OperatorPage struct {
	// Records are the newest first.
	Records []audit.Record
	// People and Companies are the names of those the records name.
	People    map[uuid.UUID]string
	Companies map[uuid.UUID]string
	// Next is where the page after this one starts, nil after the last.
	Next *audit.Place
}

// Search is a page of every company's log, for the operator's investigations
// (AC-042.7).
func (r *Reader) Search(ctx context.Context, by identity.Actor, f audit.Filter) (OperatorPage, error) {
	if !by.IsPlatformAdmin() {
		return OperatorPage{}, identity.ErrNotAllowed
	}
	rows, err := store.New(r.db).SearchAuditLogs(ctx, store.SearchAuditLogsParams{
		TenantID: database.OrNull(f.TenantID),
		Action:   database.OrNull(string(f.Action)),
		Ip:       database.OrNull(f.IP),
		Since:    database.OrNull(f.Since),
		Until:    database.OrNull(f.Until),
		AfterAt:  database.OrNull(f.After.At),
		AfterID:  database.OrNull(f.After.ID),
		MaxRows:  pageLength + 1,
	})
	if err != nil {
		return OperatorPage{}, fmt.Errorf("search the audit log: %w", err)
	}
	var out OperatorPage
	out.Records, out.Next = pageOf(rows)
	if out.People, err = r.people.Names(ctx, namedIn(out.Records)); err != nil {
		return OperatorPage{}, fmt.Errorf("find the people in the audit log: %w", err)
	}
	if out.Companies, err = r.companies.Names(ctx, r.db, companiesIn(out.Records)); err != nil {
		return OperatorPage{}, fmt.Errorf("find the companies in the audit log: %w", err)
	}
	return out, nil
}

// pageOf are the records of a page, read with one more than it holds to see
// whether there is a next.
func pageOf(rows []store.AuditLog) ([]audit.Record, *audit.Place) {
	var next *audit.Place
	if len(rows) > pageLength {
		rows = rows[:pageLength]
		last := rows[pageLength-1]
		next = &audit.Place{At: last.CreatedAt, ID: last.ID}
	}
	out := make([]audit.Record, len(rows))
	for i, r := range rows {
		out[i] = audit.Record{
			ID:         r.ID,
			TenantID:   database.OrZero(r.TenantID),
			UserID:     database.OrZero(r.UserID),
			Action:     audit.Action(r.Action),
			EntityType: r.EntityType,
			EntityID:   database.OrZero(r.EntityID),
			OldValue:   r.OldValue,
			NewValue:   r.NewValue,
			IP:         database.OrZero(r.IpAddress),
			UserAgent:  database.OrZero(r.UserAgent),
			At:         r.CreatedAt,
		}
	}
	return out, next
}

// namedIn are the people that records name: who acted, and whom they did it
// to.
func namedIn(records []audit.Record) []uuid.UUID {
	var ids []uuid.UUID
	for _, r := range records {
		if r.UserID != uuid.Nil {
			ids = append(ids, r.UserID)
		}
		if r.EntityType == audit.OnPerson && r.EntityID != uuid.Nil {
			ids = append(ids, r.EntityID)
		}
	}
	return ids
}

// companiesIn are the companies that records name: whose log it is, and what
// the operator acted on.
func companiesIn(records []audit.Record) []uuid.UUID {
	var ids []uuid.UUID
	for _, r := range records {
		if r.TenantID != uuid.Nil {
			ids = append(ids, r.TenantID)
		}
		if r.EntityType == audit.OnCompany && r.EntityID != uuid.Nil {
			ids = append(ids, r.EntityID)
		}
	}
	return ids
}
