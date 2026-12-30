package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/pkg/logger"
)

// AlertLongStop is a truck on the road standing still outside a town.
const AlertLongStop = "long_stop"

// AlertRules are what a company is alerted about on the road, and when
// (D-Alerts). A company that never changed them has DefaultAlertRules,
// which are what the checks did before the rules could be set.
type AlertRules struct {
	ProblemsOn     bool
	LateOn         bool
	LateMinutes    int
	OfflineOn      bool
	OfflineMinutes int
	StopOn         bool
	StopMinutes    int
	RouteOn        bool
	RouteKm        int
}

// DefaultAlertRules match the migration's column defaults.
var DefaultAlertRules = AlertRules{
	ProblemsOn: true, LateOn: true, LateMinutes: 0, OfflineOn: true, OfflineMinutes: 240,
	StopOn: true, StopMinutes: 45, RouteOn: true, RouteKm: 20,
}

// stopTownRadius is how close to a town's centre a stop counts as in the
// town, where trucks stand to load, unload and wait without anything wrong.
const stopTownRadius = 3000.0

// problemAlerts are the alerts a driver's report raises, which the
// company's ProblemsOn rule turns off.
var problemAlerts = []string{AlertIssueReported, AlertDelayReported}

// ProblemAlertTypes are the alerts that something has gone wrong with a
// load, for a person who wants only those.
var ProblemAlertTypes = []string{
	AlertIssueReported, AlertDeliveryHeld, AlertCustomerIssue, AlertDeliveryOnCanceled, AlertDelayReported,
}

// AlertRuleLimit is what a rule's threshold takes.
type AlertRuleLimit struct {
	Field    string
	Min, Max int
	message  string
}

// AlertRuleLimits keep each alert useful: a minute late is noise, a day
// late is news.
var AlertRuleLimits = []AlertRuleLimit{
	{"late_minutes", 0, 1440, "Running late takes 0 to 1,440 minutes."},
	{"offline_minutes", 15, 1440, "Phone offline takes 15 to 1,440 minutes."},
	{"stop_minutes", 10, 720, "A long stop takes 10 to 720 minutes."},
	{"route_km", 2, 200, "Off the route takes 2 to 200 km."},
}

func rulesFrom(r db.AlertRule) AlertRules {
	return AlertRules{
		ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: int(r.LateMinutes),
		OfflineOn: r.OfflineOn, OfflineMinutes: int(r.OfflineMinutes),
		StopOn: r.StopOn, StopMinutes: int(r.StopMinutes), RouteOn: r.RouteOn, RouteKm: int(r.RouteKm),
	}
}

// alertRules are a company's rules and their version, 0 while they are
// the ones every company starts with.
func (c *core) alertRules(ctx context.Context, q *db.Queries, tenantID uuid.UUID) (AlertRules, int32, error) {
	r, err := q.GetAlertRules(ctx, tenantID)
	if isNoRows(err) {
		return DefaultAlertRules, 0, nil
	}
	if err != nil {
		return DefaultAlertRules, 0, err
	}
	return rulesFrom(r), r.Version, nil
}

// Rules are the company's alert rules, and their version.
func (s *AlertService) Rules(ctx context.Context, tenantID uuid.UUID) (AlertRules, int32, error) {
	return s.alertRules(ctx, s.q, tenantID)
}

// SetRules changes the company's alert rules, within AlertRuleLimits.
func (s *AlertService) SetRules(ctx context.Context, p *Principal, in AlertRules, ci ClientInfo) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	given := map[string]int{"late_minutes": in.LateMinutes, "offline_minutes": in.OfflineMinutes, "stop_minutes": in.StopMinutes, "route_km": in.RouteKm}
	for _, l := range AlertRuleLimits {
		if v := given[l.Field]; v < l.Min || v > l.Max {
			return invalid(l.Field, l.message)
		}
	}
	return s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		// The company is held, since one that never changed its rules has
		// none of its own to hold.
		if _, err := q.GetTenantForUpdate(ctx, p.TenantID); err != nil {
			return err
		}
		before, version, err := s.alertRules(ctx, q, p.TenantID)
		if err != nil {
			return err
		}
		if err := CheckVersion(ctx, version); err != nil {
			return err
		}
		err = q.UpsertAlertRules(ctx, db.UpsertAlertRulesParams{
			TenantID: p.TenantID, ProblemsOn: in.ProblemsOn, LateOn: in.LateOn, LateMinutes: int32(in.LateMinutes),
			OfflineOn: in.OfflineOn, OfflineMinutes: int32(in.OfflineMinutes), StopOn: in.StopOn, StopMinutes: int32(in.StopMinutes),
			RouteOn: in.RouteOn, RouteKm: int32(in.RouteKm), UpdatedBy: database.OrNull(p.UserID),
		})
		if err != nil {
			return err
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "alert_rules_changed", "tenant", p.TenantID, before, in)
		return nil
	})
}

// ruleAllows is whether the company's rules let an alert of this type be
// raised. The periodic checks apply their own rules in their queries; this
// covers what a driver reports.
func (c *core) ruleAllows(ctx context.Context, q *db.Queries, tenantID uuid.UUID, alertType string) bool {
	if !slices.Contains(problemAlerts, alertType) {
		return true
	}
	r, _, err := c.alertRules(ctx, q, tenantID)
	if err != nil {
		c.log.ErrorContext(ctx, "alert rules", logger.Err(err))
		return true
	}
	return r.ProblemsOn
}

// CheckStops alerts on trucks that have stood still outside a town for
// longer than their company's rule allows, and resolves the alert once the
// truck moves on.
func (j *Jobs) CheckStops(ctx context.Context) error {
	stops, err := j.q.ListLongStops(ctx)
	if err != nil {
		return err
	}
	now := j.now()
	still := []uuid.UUID{}
	var raise []newAlert
	for _, st := range stops {
		place, m := geo.Nearest(st.Latitude, st.Longitude)
		if m < stopTownRadius {
			continue
		}
		still = append(still, st.ID)
		where := "on the road"
		if place.Name != "" {
			where = fmt.Sprintf("%s from %s", formatDistance(m), place.Name)
		}
		raise = append(raise, newAlert{
			TenantID: st.TenantID, ShipmentID: st.ID, DriverID: database.OrZero(st.DriverID), Type: AlertLongStop, Severity: SeverityWarning,
			Message: fmt.Sprintf("%s has stood still for %s, %s.", st.TrackingNumber, humanDuration(now.Sub(st.StoppedSince)), where),
			Episode: st.Episode,
		})
	}
	return j.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		if err := q.AcknowledgeMovedStops(ctx, still); err != nil {
			return err
		}
		for _, a := range raise {
			j.raise(ctx, q, tx, a)
		}
		return nil
	})
}

// CheckRecording alerts on trips the driver's app has stopped recording: the
// map would show an old position with nothing to say why. It resolves itself
// once the app records again.
func (j *Jobs) CheckRecording(ctx context.Context) error {
	stopped, err := j.q.ListRecordingStopped(ctx)
	if err != nil {
		return err
	}
	now := j.now()
	still := make([]uuid.UUID, 0, len(stopped))
	for _, st := range stopped {
		still = append(still, st.ID)
	}
	return j.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		if err := q.AcknowledgeRecordingAgain(ctx, still); err != nil {
			return err
		}
		for _, st := range stopped {
			what := "Ask them to open Kiflet."
			if st.LocationPermission == driversync.LocationDenied {
				what = "The phone doesn't let Kiflet use its location: ask them to allow it in the phone's settings."
			}
			j.raise(ctx, q, tx, newAlert{
				TenantID: st.TenantID, ShipmentID: st.ID, DriverID: database.OrZero(st.DriverID), Type: AlertRecordingStopped, Severity: SeverityWarning,
				Message: fmt.Sprintf("%s's phone hasn't recorded the trip of %s for %s. %s",
					st.DriverName, st.TrackingNumber, humanDuration(now.Sub(st.StoppedAt)), what),
				Episode: st.Episode,
			})
		}
		return nil
	})
}

// smsAlert texts an alert to the office staff who asked for alerts of its
// type by SMS. It counts against the company's texts like any other.
func (c *core) smsAlert(ctx context.Context, q *db.Queries, tx *database.Tx, a db.Alert) {
	to, err := q.ListAlertSMSRecipients(ctx, db.ListAlertSMSRecipientsParams{TenantID: a.TenantID, AlertType: a.AlertType})
	if err != nil {
		c.log.ErrorContext(ctx, "alert sms recipients", logger.Err(err))
		return
	}
	if len(to) == 0 {
		return
	}
	body := AlertLabel(a.AlertType) + ": " + truncate(a.Message, 220)
	if a.ShipmentID != nil {
		body += " " + c.cfg.BaseURL + "/app/shipments/" + a.ShipmentID.String()
	}
	for _, r := range to {
		c.texts.Queue(ctx, tx, notify.Text{
			TenantID: a.TenantID, ShipmentID: database.OrZero(a.ShipmentID), Phone: deref(r.Phone), Body: body, Purpose: notify.OfficeAlert,
		})
	}
}

// AlertChannel is how much of the alerts a person gets one way.
const (
	ChannelAll      = "all"
	ChannelProblems = "problems"
	ChannelNone     = "none"
	// ChannelOwn is the person's own choice of types, made on their
	// account page, which matches neither all nor problems.
	ChannelOwn = "own"
)

// ChannelOf names the set of alert types a person chose.
func ChannelOf(types []string) string {
	has := func(want []string) bool {
		if len(types) != len(want) {
			return false
		}
		for _, t := range want {
			if !slices.Contains(types, t) {
				return false
			}
		}
		return true
	}
	switch {
	case len(types) == 0:
		return ChannelNone
	case has(AlertTypes):
		return ChannelAll
	case has(ProblemAlertTypes):
		return ChannelProblems
	}
	return ChannelOwn
}

func channelTypes(channel string, own []string) ([]string, error) {
	switch channel {
	case ChannelAll:
		return AlertTypes, nil
	case ChannelProblems:
		return ProblemAlertTypes, nil
	case ChannelNone:
		return []string{}, nil
	case ChannelOwn, "":
		return own, nil
	}
	return nil, invalid("channel", "Choose how each person gets alerts.")
}

// Recipient is how one member of staff gets alerts.
type Recipient struct {
	UserID uuid.UUID
	Email  string // a channel
	SMS    string
}

// SetRecipients sets how each member of staff gets alerts by email and by
// SMS (D-Alerts, "who gets them"). Anyone not listed is left as they are.
func (s *AlertService) SetRecipients(ctx context.Context, p *Principal, in []Recipient, ci ClientInfo) error {
	if !p.CanManageCompany() {
		return ErrUnauthorized
	}
	return s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		changes := map[string]any{}
		for _, r := range in {
			u, err := s.user(ctx, q, p.TenantID, r.UserID)
			if err != nil || u.Role == "driver" {
				return notFound("Person not found.")
			}
			emails, err := channelTypes(r.Email, u.AlertEmails)
			if err != nil {
				return err
			}
			texts, err := channelTypes(r.SMS, u.AlertSms)
			if err != nil {
				return err
			}
			if len(texts) > 0 && u.Phone == nil {
				return invalid("sms", u.FullName+" has no phone number for texts. Add one on the Team page first.")
			}
			if err := q.SetAlertChannels(ctx, db.SetAlertChannelsParams{ID: u.ID, TenantID: p.TenantID, AlertEmails: emails, AlertSms: texts}); err != nil {
				return err
			}
			changes[u.FullName] = map[string]string{"email": ChannelOf(emails), "sms": ChannelOf(texts)}
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "alert_recipients_changed", "tenant", p.TenantID, nil, changes)
		return nil
	})
}

// startOfDay is midnight today in the company's time zone.
func (c *core) startOfDay() time.Time {
	t := c.Today()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// CheckRoutes alerts on loads whose truck is heading away from the
// destination (FR-033 "route deviation"), at most once per load every six
// hours.
func (j *Jobs) CheckRoutes(ctx context.Context) error {
	off, err := j.q.ListRouteDeviations(ctx)
	if err != nil {
		return err
	}
	if len(off) == 0 {
		return nil
	}
	return j.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		for _, d := range off {
			dest := "its destination"
			if d.DestinationCity != nil {
				dest = *d.DestinationCity
			}
			j.raise(ctx, q, tx, newAlert{
				TenantID: d.TenantID, ShipmentID: d.ID, DriverID: database.OrZero(d.DriverID), Type: AlertRouteDeviation, Severity: SeverityWarning,
				Message: fmt.Sprintf("%s is moving away from %s: %s from it now, %s an hour earlier.",
					d.TrackingNumber, dest, formatDistance(d.DistanceNow), formatDistance(d.DistanceBefore)),
				Episode: d.Episode,
			})
		}
		return nil
	})
}
