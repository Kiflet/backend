package text

// Who reads a code's words (docs/architecture.md, section 11: "Codes and
// their words"). The same status is "Issue" to the office, "Delayed" to
// the customer, and a button, "Report a problem", to the driver.
const (
	Office   = "office"
	Customer = "customer"
	Driver   = "driver"
)

// Kinds of codes with words.
const (
	KindStatus   = "status"
	KindReason   = "reason"
	KindRole     = "role"
	KindAlert    = "alert"
	KindHeld     = "held"    // why a delivery was held for review
	KindInvoice  = "invoice" // an invoice's state, and overdue
	KindPayment  = "payment"
	KindMove     = "move"    // a driver's button for a status, and the office's
	KindRefusal  = "refusal" // why the server refused a driver's item
	KindRemoval  = "removal" // why a load was taken off a driver's phone
	KindPriority = "priority"
	KindTicket   = "ticket" // a question to Kiflet's support

	KindTicketTab    = "ticket_tab"    // the operator's inbox's tabs
	KindJobState     = "job_state"     // how a background job is doing
	KindService      = "service"       // what Kiflet uses to reach people and be paid
	KindServiceState = "service_state" // and whether it is real

	KindConnection   = "connection"    // how lately a phone was heard from
	KindDriverGroup  = "driver_group"  // what a driver is doing now, and the list's tabs
	KindVehicleGroup = "vehicle_group" // a vehicle's, likewise
	KindVehicleType  = "vehicle_type"
	KindPaper        = "paper"       // a licence, insurance or inspection
	KindPaperState   = "paper_state" // how long it still holds
	KindRoleHelp     = "role_help"   // what a role can do
	KindShipmentTab  = "shipment_tab"
	KindCannotTake   = "cannot_take"  // why a driver can't be given a load
	KindStage        = "stage"        // of a trip, by the status that begins it
	KindSource       = "source"       // where a change was made
	KindDocument     = "document"     // kinds of a shipment's documents
	KindBoard        = "board"        // the tabs of the overview's shipments
	KindSeverity     = "severity"     // how bad an alert is
	KindInvoiceKind  = "invoice_kind" // what an invoice is for
	KindCycle        = "cycle"        // how often a plan is billed
	KindAlertTab     = "alert_tab"
	KindAlertChannel = "alert_channel" // how many of the alerts someone gets a copy of
	KindCustomerText = "customer_text" // when a customer is texted
	KindWebhookEvent = "webhook_event"
	KindWebhookState = "webhook_state" // what became of a message to a webhook
	KindSMSState     = "sms_state"     // and of a text
	KindSMSCode      = "sms_code"      // what a driver texts without data
)

// Label is a code's words for an audience, in lang: the audience's own
// (<audience>.<kind>.<code>; the customer's are <kind>.<code>, as the public
// pages name them), else the office's, in lang and then in English. A code
// with no words at all is returned as it is, so prose from an older client
// passes through.
func Label(lang, audience, kind, code string) string {
	if l, ok := label(lang, audience, kind, code); ok {
		return l
	}
	if l, ok := label(English, audience, kind, code); ok {
		return l
	}
	return code
}

// HasLabel reports whether a code has words for the audience in lang
// itself, its own or the office's, without falling back to English.
func HasLabel(lang, audience, kind, code string) bool {
	_, ok := label(lang, audience, kind, code)
	return ok
}

func label(lang, audience, kind, code string) (string, bool) {
	c, ok := catalogues[lang]
	if !ok {
		return "", false
	}
	own := audience + "." + kind + "." + code
	if audience == Customer {
		own = kind + "." + code
	}
	if l, ok := c[own]; ok {
		return l, true
	}
	l, ok := c[Office+"."+kind+"."+code]
	return l, ok
}
