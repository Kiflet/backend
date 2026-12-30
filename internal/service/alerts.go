package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
)

// Alert types.
const (
	AlertIssueReported      = "issue_reported"
	AlertDelayReported      = "delay_reported"
	AlertDriverOffline      = "driver_offline"
	AlertETAExceeded        = "eta_exceeded"
	AlertPODLocation        = "pod_location_mismatch"
	AlertDeliveredNoPOD     = "delivered_without_pod"
	AlertCustomerIssue      = "customer_reported_problem"
	AlertDriverMessage      = "driver_message"
	AlertSyncConflict       = "sync_conflict"
	AlertDeliveryOnCanceled = "delivery_on_cancelled"
	AlertDeliveryHeld       = "delivery_held"
	AlertPickupOverdue      = "pickup_overdue"
	AlertDriverLimitNear    = "driver_limit_near"
	AlertSMSQuotaNear       = "sms_quota_near"
	AlertSMSPaused          = "sms_paused"
	AlertDelivered          = "delivered"
	AlertRouteDeviation     = "route_deviation"
	// AlertRecordingStopped is a driver's app no longer recording a trip,
	// though its load is on the road.
	AlertRecordingStopped = "recording_stopped"
	AlertLicenceDue       = "licence_due"
	AlertInsuranceDue     = "insurance_due"
	AlertInspectionDue    = "inspection_due"
)

// DriverBack closes the alert that a driver's phone hasn't been heard from, now that it
// has.
func (s *AlertService) DriverBack(ctx context.Context, driverID uuid.UUID) error {
	return s.q.AcknowledgeDriverAlerts(ctx, db.AcknowledgeDriverAlertsParams{
		DriverID: &driverID, AlertType: AlertDriverOffline,
	})
}

// Severities.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// AlertSeverities are the severities, the worst first.
var AlertSeverities = []string{SeverityCritical, SeverityWarning, SeverityInfo}

// resolvedByCompletion are the alerts a shipment's completion makes moot.
var resolvedByCompletion = []string{AlertETAExceeded, AlertDelayReported, AlertIssueReported, AlertDriverOffline, AlertPickupOverdue, AlertLongStop, AlertRecordingStopped}

// AlertTypes lists the alert types in the order the account page offers
// them for email, most urgent first.
var AlertTypes = []string{
	AlertIssueReported, AlertDeliveryHeld, AlertCustomerIssue, AlertDeliveryOnCanceled,
	AlertDelayReported, AlertETAExceeded, AlertPickupOverdue, AlertRouteDeviation, AlertLongStop, AlertDriverOffline, AlertRecordingStopped,
	AlertPODLocation, AlertDeliveredNoPOD, AlertSyncConflict,
	AlertLicenceDue, AlertInsuranceDue, AlertInspectionDue,
	AlertDelivered, AlertDriverMessage, AlertDriverLimitNear, AlertSMSQuotaNear, AlertSMSPaused,
}

// AlertLabel is the display name of an alert type.
func AlertLabel(t string) string {
	return text.Label(text.English, text.Office, text.KindAlert, t)
}

// AlertService is the dispatcher notification centre (FR-033).
type AlertService struct{ *core }

type newAlert struct {
	TenantID   uuid.UUID
	ShipmentID uuid.UUID
	DriverID   uuid.UUID
	VehicleID  uuid.UUID
	Type       string
	Severity   string
	Message    string
	// Episode, for alerts raised by a periodic check, names the situation the
	// alert is about, such as the ETA that passed. The check raises it once:
	// dismissed, it does not return until the episode changes.
	Episode string
}

// alertsFor raises and clears the alerts an event in a shipment's history
// calls for, in the transaction of the change: it subscribes to
// shipment.* on the bus.
func (c *core) alertsFor(ctx context.Context, tx *database.Tx, ev events.Event) error {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("%s carries %T, not a shipments.Changed", ev.Type, ev.Payload)
	}
	e, sh, a := m.Change, m.Shipment, m.Actor
	q := db.New(tx)
	// failed is the first query that did. It ends the transaction, so nothing more
	// is asked of it, and the change fails with the cause.
	var failed error
	clear := func(types ...string) {
		if failed != nil {
			return
		}
		if err := q.AcknowledgeShipmentAlerts(ctx, db.AcknowledgeShipmentAlertsParams{
			TenantID: sh.TenantID, ShipmentID: database.OrNull(sh.ID), AlertTypes: types,
		}); err != nil {
			failed = fmt.Errorf("close alerts: %w", err)
		}
	}
	raise := func(driver uuid.UUID, typ, severity, msg string) {
		if failed != nil {
			return
		}
		c.raise(ctx, q, tx, newAlert{TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: driver, Type: typ, Severity: severity, Message: msg})
	}
	// Proof the office has reviewed clears the alerts about it, once none
	// is left waiting.
	clearHeld := func() {
		n, err := c.proofs.CountHeld(ctx, tx, sh.TenantID, sh.ID)
		switch {
		case err != nil:
			failed = err
		case n == 0:
			clear(AlertDeliveryHeld, AlertDeliveryOnCanceled)
		}
	}
	who := func(nobody string) string {
		if a.Name == "" {
			return nobody
		}
		return a.Name
	}

	switch e.Type {
	case "status_changed":
		switch e.To {
		// A report replaces an open alert about an earlier problem or
		// delay on the load, which would otherwise hide it: a breakdown,
		// then a delay, then an accident is news three times.
		case model.StatusIssue:
			clear(AlertIssueReported)
			raise(database.OrZero(sh.DriverID), AlertIssueReported, SeverityCritical, fmt.Sprintf("%s reported a problem on %s: %s%s",
				who("The driver"), sh.TrackingNumber, model.ReasonLabel(e.Reason), noteSuffix(e.Note)))
		case model.StatusDelayed:
			clear(AlertDelayReported)
			raise(database.OrZero(sh.DriverID), AlertDelayReported, SeverityWarning, fmt.Sprintf("%s reported a delay on %s: %s%s",
				who("The driver"), sh.TrackingNumber, model.ReasonLabel(e.Reason), noteSuffix(e.Note)))
		case model.StatusInTransit:
			clear(AlertDelayReported, AlertIssueReported)
		case model.StatusCancelled:
			clear(resolvedByCompletion...)
		case model.StatusDelivered:
			clear(resolvedByCompletion...)
			if e.By == model.ActorDriverSMS {
				raise(database.OrZero(sh.DriverID), AlertDeliveredNoPOD, SeverityWarning, fmt.Sprintf(
					"%s reported %s delivered by SMS, without a signature or photos. Confirm with the customer.", who("The driver"), sh.TrackingNumber))
			}
			if failed != nil {
				return failed
			}
			t, err := c.tenant(ctx, q, sh.TenantID)
			if err != nil {
				return err
			}
			if t.AlertOnDelivery {
				to := ""
				if e.Recipient != "" {
					to = " to " + e.Recipient
				}
				raise(database.OrZero(sh.DriverID), AlertDelivered, SeverityInfo, fmt.Sprintf("%s was delivered%s in %s.",
					sh.TrackingNumber, to, shipments.Place(sh.DestinationCity, sh.DestinationAddress)))
			}
		}

	case "status_updated":
		if e.Dated {
			break // told by SMS already
		}
		// The new alert replaces the open one, which described the old cause.
		typ, severity, what := AlertDelayReported, SeverityWarning, "delay"
		if e.To == model.StatusIssue {
			typ, severity, what = AlertIssueReported, SeverityCritical, "problem"
		}
		clear(typ)
		raise(database.OrZero(sh.DriverID), typ, severity, fmt.Sprintf("%s updated the %s on %s: %s%s",
			who("The driver"), what, sh.TrackingNumber, model.ReasonLabel(e.Reason), noteSuffix(e.Note)))

	case "conflict":
		if e.To == model.StatusIssue || e.To == model.StatusDelayed {
			raise(database.OrZero(sh.DriverID), AlertSyncConflict, SeverityWarning, fmt.Sprintf(
				"%s reported %s on %s while offline, after the shipment had been changed to %s.",
				a.Name, strings.ToLower(model.StatusLabel(e.To)), sh.TrackingNumber, model.StatusLabel(sh.Status)))
		}

	case "pod_held":
		recipient, _ := e.Details["recipient"].(string)
		held, _ := e.Details["reason"].(string)
		raise(e.DriverID, AlertDeliveryHeld, SeverityCritical, fmt.Sprintf(
			"%s recorded delivery of %s to %s at %s. %s Accept or dismiss it on the shipment page.",
			who("A driver"), sh.TrackingNumber, recipient, e.OccurredAt.In(c.cfg.Location).Format("2 Jan 15:04"), proof.WhyHeld(text.Office, held)))

	case "pod_recorded":
		if p := e.POD; p != nil {
			switch {
			case p.HaveFix && !p.Verified && sh.DestinationLat != nil:
				msg := fmt.Sprintf("Delivery of %s was recorded %s from the destination.", sh.TrackingNumber, formatDistance(p.Distance))
				if p.Reason != "" {
					msg += " The driver's reason: " + model.ReasonLabel(p.Reason) + "."
				}
				raise(p.Driver, AlertPODLocation, SeverityWarning, msg)
			case !p.HaveFix:
				raise(p.Driver, AlertPODLocation, SeverityInfo, fmt.Sprintf(
					"Delivery of %s was recorded without a GPS fix, so its location could not be checked.", sh.TrackingNumber))
			}
		}
		if sh.Status == model.StatusDelivered {
			// The office confirmed it first, by phone or from the driver's
			// SMS; this is the proof it lacked.
			clear(AlertDeliveredNoPOD)
		}

	case "pod_accepted":
		clearHeld()
		clear(AlertDeliveredNoPOD)

	case "pod_dismissed":
		clearHeld()

	case "customer_issue":
		raise(database.OrZero(sh.DriverID), AlertCustomerIssue, SeverityCritical, fmt.Sprintf("%s reported a problem with %s: %s",
			a.Name, sh.TrackingNumber, truncate(e.Note, 200)))

	case "message":
		if a.IsDriver() {
			raise(a.UserID, AlertDriverMessage, SeverityInfo, fmt.Sprintf("%s on %s: %s", a.Name, sh.TrackingNumber, truncate(e.Note, 200)))
		}
	}
	return failed
}

// raise records an alert within the caller's transaction and pushes it to
// dashboards after commit. An identical open alert, or an earlier alert of
// the same episode, makes this a no-op.
func (c *core) raise(ctx context.Context, q *db.Queries, tx *database.Tx, a newAlert) {
	// The timed checks raise many companies' alerts in one transaction: each
	// is written, and its people found, as its company's work.
	ctx = database.ForCompany(ctx, a.TenantID)
	if !c.ruleAllows(ctx, q, a.TenantID, a.Type) {
		return
	}
	row, err := q.CreateAlert(ctx, db.CreateAlertParams{
		TenantID:   a.TenantID,
		ShipmentID: database.OrNull(a.ShipmentID),
		DriverID:   database.OrNull(a.DriverID),
		VehicleID:  database.OrNull(a.VehicleID),
		AlertType:  a.Type,
		Severity:   a.Severity,
		Message:    a.Message,
		Episode:    toText(a.Episode),
	})
	if isNoRows(err) {
		return
	}
	if err != nil {
		c.log.ErrorContext(ctx, "create alert", logger.Err(err), slog.String("type", a.Type))
		return
	}
	c.emailAlert(ctx, q, tx, row)
	c.smsAlert(ctx, q, tx, row)
	tx.AfterCommit(func() {
		c.live.Send(ctx, row.TenantID, live.Update{Kind: live.Alert, Data: map[string]any{
			"id":          row.ID.String(),
			"type":        row.AlertType,
			"label":       AlertLabel(row.AlertType),
			"severity":    row.Severity,
			"message":     row.Message,
			"shipment_id": uuidString(database.OrZero(row.ShipmentID)),
		}})
	})
}

// emailAlert sends a copy of an alert to the office staff who asked for
// alerts of its type by email (FR-033 AC-033.4).
func (c *core) emailAlert(ctx context.Context, q *db.Queries, tx *database.Tx, a db.Alert) {
	to, err := q.ListAlertEmailRecipients(ctx, db.ListAlertEmailRecipientsParams{TenantID: a.TenantID, AlertType: a.AlertType})
	if err != nil {
		c.log.ErrorContext(ctx, "alert email recipients", logger.Err(err))
		return
	}
	link := c.cfg.BaseURL + "/app/alerts"
	switch {
	case a.ShipmentID != nil:
		link = c.cfg.BaseURL + "/app/shipments/" + a.ShipmentID.String()
	case a.VehicleID != nil:
		link = c.cfg.BaseURL + "/app/vehicles/" + a.VehicleID.String()
	case a.DriverID != nil:
		link = c.cfg.BaseURL + "/app/drivers/" + a.DriverID.String()
	}
	for _, r := range to {
		c.emails.Queue(ctx, tx, notify.Email{
			TenantID: a.TenantID, To: deref(r.Email), Name: r.FullName, Purpose: notify.EmailAlert,
			Subject: AlertLabel(a.AlertType) + ": " + truncate(a.Message, 80),
			Paragraphs: []string{
				a.Message, "Open it in " + c.cfg.AppName + ": " + link,
				"You get this because you chose to have these alerts emailed. Change that under Account in " + c.cfg.AppName + ".",
			},
		})
	}
}

// AlertEmails are the types of alerts that are emailed to the caller.
func (s *AlertService) AlertEmails(ctx context.Context, p *Principal) ([]string, error) {
	u, err := s.user(ctx, s.q, p.TenantID, p.UserID)
	if isNoRows(err) {
		return nil, identity.ErrNoUser
	}
	return u.AlertEmails, err
}

// Staff are the people of a company's office, whom alerts are sent to.
func (s *AlertService) Staff(ctx context.Context, tenantID uuid.UUID) ([]db.User, error) {
	staff, err := s.users.Staff(ctx, s.pool, tenantID)
	out := make([]db.User, len(staff))
	for i, u := range staff {
		out[i] = db.User(u)
	}
	return out, err
}

// SetAlertEmails chooses which alert types are emailed to the caller.
func (s *AlertService) SetAlertEmails(ctx context.Context, p *Principal, types []string) error {
	if p.IsDriver() || p.IsPlatformAdmin() {
		return ErrUnauthorized
	}
	keep := []string{}
	for _, t := range AlertTypes {
		if contains(types, t) {
			keep = append(keep, t)
		}
	}
	return s.q.SetAlertEmails(ctx, db.SetAlertEmailsParams{AlertTypes: keep, ID: p.UserID, TenantID: p.TenantID})
}

// AboutCustomer reports whether an alert of this type is about something
// the customer should hear of: the office is offered to text them.
func AboutCustomer(alertType string) bool {
	switch alertType {
	case AlertCustomerIssue, AlertETAExceeded, AlertDelayReported, AlertIssueReported, AlertLongStop:
		return true
	}
	return false
}

// AlertFilter narrows the alert list.
type AlertFilter struct {
	OpenOnly bool
	// Type is one alert type, or empty for all.
	Type string
	// ResolvedSince, when set, keeps the alerts resolved since then.
	ResolvedSince time.Time
	Severities    []string
	Page          int
	PerPage       int
}

// Count is how many alerts a filter finds.
func (s *AlertService) Count(ctx context.Context, tenantID uuid.UUID, f AlertFilter) (int64, error) {
	p := db.CountAlertsParams{TenantID: tenantID, OpenOnly: f.OpenOnly, Severities: append([]string{}, f.Severities...), AlertType: toText(f.Type)}
	if !f.ResolvedSince.IsZero() {
		p.ResolvedSince = database.OrNull(f.ResolvedSince)
	}
	return s.q.CountAlerts(ctx, p)
}

// List returns a page of alerts and the total matching.
func (s *AlertService) List(ctx context.Context, tenantID uuid.UUID, f AlertFilter) ([]db.ListAlertsRow, int64, error) {
	limit, offset := pageBounds(f.Page, f.PerPage)
	sev := f.Severities
	if sev == nil {
		sev = []string{}
	}
	var since *time.Time
	if !f.ResolvedSince.IsZero() {
		since = database.OrNull(f.ResolvedSince)
	}
	rows, err := s.q.ListAlerts(ctx, db.ListAlertsParams{
		TenantID: tenantID, OpenOnly: f.OpenOnly, Severities: sev, AlertType: toText(f.Type), ResolvedSince: since,
		RowLimit: limit, RowOffset: offset,
	})
	if err != nil {
		return nil, 0, err
	}
	total, err := s.Count(ctx, tenantID, f)
	return rows, total, err
}

// Unread counts the open alerts raised since this person last opened the
// alert list, for their header badge. Each person's badge is their own.
func (s *AlertService) Unread(ctx context.Context, p *Principal) (int64, error) {
	return s.q.CountUnreadAlerts(ctx, db.CountUnreadAlertsParams{TenantID: p.TenantID, UserID: p.UserID})
}

// Acknowledge marks an alert handled.
func (s *AlertService) Acknowledge(ctx context.Context, p *Principal, id uuid.UUID, note string) error {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 300 {
		return invalid("note", "Keep the note to 300 characters.")
	}
	n, err := s.q.AcknowledgeAlert(ctx, db.AcknowledgeAlertParams{ID: id, TenantID: p.TenantID, AcknowledgedBy: database.OrNull(p.UserID), ResolutionNote: toText(note)})
	if err == nil && n == 0 {
		return notFound("That alert doesn't exist.")
	}
	return err
}

// TodayStart is when the company's day began, for "resolved today".
func (s *AlertService) TodayStart() time.Time { return s.startOfDay() }

// MarkSeen clears this person's badge, not anyone else's.
func (s *AlertService) MarkSeen(ctx context.Context, p *Principal) error {
	return s.q.MarkAlertsSeen(ctx, db.MarkAlertsSeenParams{UserID: p.UserID, TenantID: p.TenantID})
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return " — " + truncate(note, 140)
}

func formatDistance(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%.0f m", m)
	}
	return fmt.Sprintf("%.1f km", m/1000)
}
