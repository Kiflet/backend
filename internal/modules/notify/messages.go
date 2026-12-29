package notify

import (
	"time"

	"github.com/google/uuid"
)

// Purpose is why a text is sent. It is stored with the text.
type Purpose string

// The purposes of a text.
const (
	CustomerUpdate Purpose = "customer_update" // what a load's customer is told of it
	DriverAssigned Purpose = "driver_assigned" // a load given to a driver
	DriverMessage  Purpose = "driver_message"  // anything else the office tells a driver
	DriverReply    Purpose = "driver_reply"    // the answer to a text from a driver
	OfficeAlert    Purpose = "alert"           // an alert, to the office staff who want it texted
	Credential     Purpose = "credential"      // a password or PIN to sign in with
	Code           Purpose = "otp"             // a code that proves a number is someone's
	Received       Purpose = "inbound"         // a text that Kiflet was sent
)

// Secret says whether a text carries a password or a code. Its words are
// forgotten once it has gone, it goes ahead of the others because someone is
// waiting for it, and it reaches a phone that opted out: its owner asked.
func (p Purpose) Secret() bool { return p == Credential || p == Code }

// QuietAfter is how long after a driver's app was last heard from what the office
// writes to them goes by SMS as well (FR-035 AC-035.1). The app shows messages
// only once it syncs, which it doesn't without data.
const QuietAfter = 15 * time.Minute

// Text is an SMS to send.
type Text struct {
	// TenantID is whose text it is; none for one that no company sends.
	TenantID uuid.UUID
	// ShipmentID is the load it is about, if any.
	ShipmentID uuid.UUID
	Phone      string
	Body       string
	Purpose    Purpose
}

// TextReport is what the SMS provider says became of a text.
type TextReport struct {
	// MessageID is the provider's name for the text.
	MessageID string
	// Status is the provider's word for what happened, and Detail why.
	Status string
	Detail string
	// At is when it happened, if the provider says.
	At time.Time
}

// ReceivedText is a text sent to Kiflet's number.
type ReceivedText struct {
	From string
	Body string
	// MessageID is the provider's name for the text, when it gives one. A
	// text that comes again under the same name is handled once.
	MessageID string
}

// Handled says what a received text did, for whoever tries it out in the
// settings and for the provider.
type Handled struct {
	// Outcome is recorded, unchanged, refused, replied, opted_out, opted_in,
	// unknown_sender, bad_number or duplicate.
	Outcome string
	// Detail says the same in words.
	Detail string
	// Reply is the text sent back, if any.
	Reply string
}

// EmailPurpose is why an email is sent. It is stored with the email.
type EmailPurpose string

// The purposes of an email.
const (
	EmailPasswordReset EmailPurpose = "password_reset"
	EmailVerification  EmailPurpose = "email_verification"
	EmailInvoice       EmailPurpose = "invoice"
	EmailReceipt       EmailPurpose = "receipt"
	EmailBilling       EmailPurpose = "billing_notice"
	EmailAlert         EmailPurpose = "alert"
	EmailSupport       EmailPurpose = "support"
)

// Secret says whether an email carries a link that resets a password or
// proves an address is someone's. Its words are forgotten once it has gone.
func (p EmailPurpose) Secret() bool { return p == EmailPasswordReset || p == EmailVerification }

// Email is an email to send.
type Email struct {
	// TenantID is the company it is about; none for the platform's own.
	TenantID uuid.UUID
	To       string
	// Name is who it greets, by their first name.
	Name       string
	Subject    string
	Paragraphs []string
	Purpose    EmailPurpose
}
