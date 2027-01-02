package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// longestNote is how long what was done about an alert may be, in characters.
const longestNote = 300

// Inbox is the office's list of alerts.
type Inbox struct {
	db   db
	zone *time.Location
	now  func() time.Time
}

// NewInbox makes an Inbox. zone is where the companies are.
func NewInbox(conn db, zone *time.Location, now func() time.Time) *Inbox {
	return &Inbox{db: conn, zone: zone, now: now}
}

// Asked is the part of the list that someone asks for.
type Asked struct {
	Tab domain.Tab
	// Type and Severity are the ones to show; empty for all.
	Type     string
	Severity string
	// Number is the page, from 1, and Length how many alerts it has.
	Number, Length int
}

// Page is that part.
type Page struct {
	Alerts []domain.Listed
	// Counts are how many alerts each tab has, of what was asked for.
	Counts map[domain.Tab]int
}

// Page is a page of a company's alerts, the newest first.
func (i *Inbox) Page(ctx context.Context, tenantID uuid.UUID, asked Asked) (Page, error) {
	out := Page{Counts: make(map[domain.Tab]int, len(domain.Tabs))}
	for _, tab := range domain.Tabs {
		of := asked
		of.Tab = tab
		n, err := i.count(ctx, tenantID, of)
		if err != nil {
			return Page{}, err
		}
		out.Counts[tab] = n
	}
	var err error
	out.Alerts, err = i.list(ctx, tenantID, asked)
	return out, err
}

// Open are the newest of a company's open alerts, and how many there are in all.
func (i *Inbox) Open(ctx context.Context, tenantID uuid.UUID, most int) ([]domain.Listed, int, error) {
	asked := Asked{Tab: domain.TabOpen, Number: 1, Length: most}
	alerts, err := i.list(ctx, tenantID, asked)
	if err != nil {
		return nil, 0, err
	}
	n, err := i.count(ctx, tenantID, asked)
	return alerts, n, err
}

// filterOf is the part of the list that is asked for, as the queries take it.
func (i *Inbox) filterOf(tenantID uuid.UUID, asked Asked) store.CountAlertsParams {
	p := store.CountAlertsParams{
		TenantID: tenantID, OpenOnly: asked.Tab == domain.TabOpen,
		AlertType: database.OrNull(asked.Type), Severities: []string{},
	}
	if asked.Severity != "" {
		p.Severities = []string{asked.Severity}
	}
	if asked.Tab == domain.TabResolved {
		now := i.now().In(i.zone)
		p.ResolvedSince = new(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, i.zone))
	}
	return p
}

func (i *Inbox) count(ctx context.Context, tenantID uuid.UUID, asked Asked) (int, error) {
	n, err := store.New(i.db).CountAlerts(ctx, i.filterOf(tenantID, asked))
	if err != nil {
		return 0, fmt.Errorf("count a company's alerts: %w", err)
	}
	return int(n), nil
}

func (i *Inbox) list(ctx context.Context, tenantID uuid.UUID, asked Asked) ([]domain.Listed, error) {
	limit, offset := database.Page(asked.Number, asked.Length)
	f := i.filterOf(tenantID, asked)
	rows, err := store.New(i.db).ListAlerts(ctx, store.ListAlertsParams{
		TenantID: f.TenantID, OpenOnly: f.OpenOnly, Severities: f.Severities, AlertType: f.AlertType,
		ResolvedSince: f.ResolvedSince, RowLimit: limit, RowOffset: offset,
	})
	if err != nil {
		return nil, fmt.Errorf("list a company's alerts: %w", err)
	}
	out := make([]domain.Listed, len(rows))
	for n, r := range rows {
		out[n] = listed(r)
	}
	return out, nil
}

func listed(r store.ListAlertsRow) domain.Listed {
	out := domain.Listed{ID: r.ID, Type: r.AlertType, Severity: r.Severity, Message: r.Message, At: r.CreatedAt}
	if r.ShipmentID != nil {
		out.Load = &domain.Load{
			ID: *r.ShipmentID, TrackingNumber: database.OrZero(r.TrackingNumber), Destination: r.DestinationCity,
			Customer: domain.Customer{Name: database.OrZero(r.CustomerName), Phone: database.OrZero(r.CustomerPhone)},
		}
	}
	if r.DriverID != nil {
		out.Driver = &domain.Driver{ID: *r.DriverID, Name: database.OrZero(r.DriverName), Phone: r.DriverPhone}
	}
	if r.VehicleID != nil {
		out.Vehicle = &domain.Vehicle{ID: *r.VehicleID, Plate: database.OrZero(r.VehiclePlate)}
	}
	if r.AcknowledgedAt != nil {
		out.Resolved = &domain.Resolution{
			At: *r.AcknowledgedAt, By: r.ResolvedByName, Note: database.OrZero(r.ResolutionNote),
		}
	}
	return out
}

// Unread is how many open alerts were raised since a person last opened the list: each
// has a badge of their own.
func (i *Inbox) Unread(ctx context.Context, tenantID, userID uuid.UUID) (int, error) {
	n, err := store.New(i.db).CountUnreadAlerts(ctx, store.CountUnreadAlertsParams{TenantID: tenantID, UserID: userID})
	if err != nil {
		return 0, fmt.Errorf("count the alerts a person hasn't seen: %w", err)
	}
	return int(n), nil
}

// MarkSeen clears the badge of whoever asks, and no one else's.
func (i *Inbox) MarkSeen(ctx context.Context, by identity.Actor) error {
	err := store.New(i.db).MarkAlertsSeen(ctx, store.MarkAlertsSeenParams{UserID: by.UserID, TenantID: by.TenantID})
	if err != nil {
		return fmt.Errorf("mark the alerts as seen: %w", err)
	}
	return nil
}

// Resolve closes an alert, with a note of what was done. One that is closed already keeps
// who closed it, and when.
func (i *Inbox) Resolve(ctx context.Context, by identity.Actor, id uuid.UUID, note string) error {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > longestNote {
		return apperror.Invalid("note", "Keep the note to 300 characters.")
	}
	n, err := store.New(i.db).AcknowledgeAlert(ctx, store.AcknowledgeAlertParams{
		ID: id, TenantID: by.TenantID, AcknowledgedBy: database.OrNull(by.UserID),
		ResolutionNote: database.OrNull(note),
	})
	if err != nil {
		return fmt.Errorf("resolve an alert: %w", err)
	}
	if n == 0 {
		return apperror.NotFound("That alert doesn't exist.")
	}
	return nil
}
