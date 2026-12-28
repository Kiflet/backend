package web

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type auditChange struct{ Field, From, To string }

//nolint:gosec // G101: the names of audited actions, not credentials
var auditActions = map[string]string{
	"login":                      "Signed in",
	"login_failed":               "Failed sign-in",
	"login_locked":               "Account locked after failed sign-ins",
	"password_changed":           "Changed their password",
	"pin_changed":                "Changed their PIN",
	"pin_reset":                  "Reset their PIN by SMS",
	"credential_reset":           "Issued a temporary sign-in",
	"driver_created":             "Added a driver",
	"driver_updated":             "Edited a driver",
	"staff_created":              "Added a team member",
	"staff_updated":              "Edited a team member",
	"user_deactivated":           "Deactivated an account",
	"user_reactivated":           "Reactivated an account",
	"vehicle_created":            "Added a vehicle",
	"vehicle_updated":            "Edited a vehicle",
	"settings_updated":           "Changed company settings",
	"alert_rules_changed":        "Changed when to alert",
	"alert_recipients_changed":   "Changed who gets alerts",
	"shipments_imported":         "Imported shipments from a file",
	"company_signup":             "Created the company",
	"password_reset_requested":   "Asked for a password reset link",
	"password_reset":             "Reset their password by email",
	"email_verified":             "Confirmed their email address",
	"pod_accepted":               "Accepted a held delivery",
	"pod_dismissed":              "Dismissed a held delivery",
	"tenant_suspended":           "Suspended a company",
	"tenant_restored":            "Restored a company",
	"plan_chosen":                "Chose a plan",
	"payment_started":            "Started a payment",
	"invoice_paid":               "Invoice paid",
	"invoice_marked_paid":        "Recorded a bank transfer",
	"invoice_voided":             "Cancelled an invoice",
	"payment_refund_due":         "Payment to refund",
	"payment_refunded":           "Payment refunded",
	"subscription_renewed":       "Subscription renewed",
	"renewal_cancelled":          "Turned off renewal",
	"renewal_resumed":            "Turned renewal back on",
	"trial_extended":             "Extended a free trial",
	"enterprise_offer_set":       "Set Enterprise terms",
	"enterprise_offer_withdrawn": "Withdrew Enterprise terms",
	"drivers_messaged":           "Messaged every driver on the road",
	"logout":                     "Signed out",
	"user_anonymised":            "Removed a former member's details",
	"data_exported":              "Downloaded the company's data",
	"tenant_deleted":             "Deleted a company",
	"api_key_created":            "Made an API key",
	"api_key_revoked":            "Revoked an API key",
	"webhook_created":            "Added a webhook",
	"webhook_updated":            "Changed a webhook",
	"webhook_paused":             "Paused a webhook",
	"webhook_resumed":            "Resumed a webhook",
	"webhook_secret_rolled":      "Gave a webhook a new secret",
	"webhook_deleted":            "Removed a webhook",
}

// auditLabel is an audited action in words; one without any is its code's.
func auditLabel(action string) string {
	return cmp.Or(auditActions[action], strings.ReplaceAll(action, "_", " "))
}

// auditDiff lists the fields that differ between the old and new values,
// by name.
func auditDiff(oldRaw, newRaw []byte) []auditChange {
	var before, after map[string]any
	_ = json.Unmarshal(oldRaw, &before)
	_ = json.Unmarshal(newRaw, &after)
	var out []auditChange
	for k, nv := range after {
		ov, had := before[k]
		if had && fmt.Sprint(ov) == fmt.Sprint(nv) {
			continue
		}
		c := auditChange{Field: strings.ReplaceAll(k, "_", " "), To: auditValue(nv)}
		if had {
			c.From = auditValue(ov)
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b auditChange) int { return cmp.Compare(a.Field, b.Field) })
	return out
}

// auditValue is a recorded value as people read it: a large number without
// an exponent, and nothing for null.
func auditValue(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// auditName is the "name" an audit row recorded, such as a deleted
// company's.
func auditName(raw []byte) string {
	for _, c := range auditDiff(nil, raw) {
		if c.Field == "name" {
			return c.To
		}
	}
	return ""
}
