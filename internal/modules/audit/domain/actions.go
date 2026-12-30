// Package domain is the audit module's rules, without a database: the words
// for what is recorded, and what a record says changed.
package domain

import (
	"cmp"
	"slices"
	"strings"
)

// Action is the code of something that was done, such as "password_changed".
type Action string

//nolint:gosec // G101: the names of audited actions, not credentials
var words = map[Action]string{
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
	"licence_reminder_sent":      "Reminded a driver of their licence",
	"shipments_imported":         "Imported shipments from a file",
	"document_added":             "Added a document to a shipment",
	"document_removed":           "Removed a document from a shipment",
	"charge_added":               "Added a charge to a shipment",
	"charge_removed":             "Removed a charge from a shipment",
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

// Words are what the office reads for an action; one without any is read as
// its code.
func (a Action) Words() string {
	return cmp.Or(words[a], strings.ReplaceAll(string(a), "_", " "))
}

// Actions are the actions that have words, in the order of their words.
func Actions() []Action {
	out := make([]Action, 0, len(words))
	for a := range words {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Action) int { return strings.Compare(a.Words(), b.Words()) })
	return out
}
