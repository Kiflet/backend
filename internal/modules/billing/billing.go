// Package billing is what companies pay for Kiflet (FR-043 to FR-045): plans and changing
// them, invoices, payments, renewals and the texts beyond a plan's, and the read-only mode
// that follows an ended trial or an unpaid invoice.
//
// A company pays for a period in advance. An upgrade applies once its prorated invoice is
// paid; a downgrade, or a change in how often it is billed, waits for the end of the
// period. Renewal and usage invoices are debts: unpaid for a week after they were due, they
// make the company read-only. Plan invoices (subscription and upgrade) are offers: unpaid,
// they lapse.
//
// Other modules ask it whether a company may take on new work, and how many drivers and
// texts its plan allows, through the interfaces that they declare (app.Accounts).
package billing
