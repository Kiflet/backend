// Package alerts is the alerts module (docs/architecture.md, section 4): what a
// company's office is told of on its own account (FR-033), by whom among them it is
// also got by email or SMS, and the rules a company sets. It owns alerts and
// alert_rules, and of users what each person has seen and gets copies of (alerts_seen_at,
// alert_emails and alert_sms).
//
// This package is what other modules may use of it: its types. The rules are in domain,
// the use cases in app and the API's operations in http.
package alerts

import "github.com/kiflet/backend/internal/modules/alerts/domain"

// Alert is something that a company's office should know of.
type Alert = domain.Alert

// Listed is an alert on the office's list.
type Listed = domain.Listed

// What the modules that raise an alert themselves tell of.
const (
	DriverLimitNear = domain.DriverLimitNear
	SMSQuotaNear    = domain.SMSQuotaNear
)

// Info is the severity of what only needs knowing.
const Info = domain.Info
