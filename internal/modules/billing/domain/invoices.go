package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/pkg/payments"
)

// What an invoice is for. The first two are offers, which lapse unpaid; the others are
// debts.
const (
	ForPlan    = "subscription"
	ForUpgrade = "upgrade"
	ForRenewal = "renewal"
	ForTexts   = "usage"
)

// InvoiceKinds are what an invoice can be for.
var InvoiceKinds = []string{ForPlan, ForUpgrade, ForRenewal, ForTexts}

// The states of an invoice. Overdue is how people read an open one past its due date.
const (
	InvoiceOpen    = "open"
	InvoicePaid    = "paid"
	InvoiceVoid    = "void"
	InvoiceOverdue = "overdue"
)

// InvoiceStates are an invoice's states as people read them.
var InvoiceStates = []string{InvoiceOpen, InvoicePaid, InvoiceVoid, InvoiceOverdue}

// Line is one charge on an invoice. Its names are stored.
type Line struct {
	Description string `json:"description"`
	Quantity    int64  `json:"quantity"`
	Unit        int64  `json:"unit_santim"`
	Amount      int64  `json:"amount_santim"`
}

func line(description string, quantity, unit int64) Line {
	return Line{Description: description, Quantity: quantity, Unit: unit, Amount: quantity * unit}
}

// Texts is what an invoice for texts charged for. It is kept with the invoice because the
// log of texts that it was counted from is deleted after 180 days (AC-045.5).
type Texts struct {
	Month    string `json:"month"`
	Sent     int64  `json:"sent"`
	Included int32  `json:"included"`
	Extra    int64  `json:"extra"`
}

// Draft is an invoice about to be issued.
type Draft struct {
	Kind  string
	Plan  string
	Cycle string
	// Period is what it pays for; nil for a first period, which starts when it is paid for.
	Period *Period
	Lines  []Line
	Texts  *Texts
	Due    time.Time
	// Intro opens the email that sends the invoice.
	Intro string
}

// Totals are what a draft asks for: its lines, the VAT on them, and both.
func (d Draft) Totals() (subtotal, vat, total int64) {
	for _, l := range d.Lines {
		subtotal += l.Amount
	}
	vat = VAT(subtotal)
	return subtotal, vat, subtotal + vat
}

// Invoice is what a company is asked to pay.
type Invoice struct {
	ID uuid.UUID
	// Company is whose it is, and CompanyName what that is called now; no ID for one that
	// was deleted.
	Company     *uuid.UUID
	CompanyName string
	Number      string
	Kind        string
	Plan        string
	Cycle       string
	PeriodStart *time.Time
	PeriodEnd   *time.Time
	Lines       []Line
	Texts       *Texts
	Subtotal    int64
	VAT         int64
	Total       int64
	Status      string
	IssuedAt    time.Time
	DueAt       time.Time
	PaidAt      *time.Time
	VoidedAt    *time.Time
	// BilledTo is the company as it was when the invoice was issued.
	BilledTo BilledTo
}

// BilledTo is who an invoice is made out to.
type BilledTo struct {
	Name string
	TIN  *string
	City *string
}

// State is the invoice's as people read it.
func (i Invoice) State(now time.Time) string {
	if i.Status == InvoiceOpen && i.DueAt.Before(now) {
		return InvoiceOverdue
	}
	return i.Status
}

// Lapses says whether the invoice is an offer, which lapses unpaid, rather than a debt.
func (i Invoice) Lapses() bool { return i.Kind == ForPlan || i.Kind == ForUpgrade }

// Payable refuses an invoice that is no longer open.
func (i Invoice) Payable() error {
	switch i.Status {
	case InvoicePaid:
		return apperror.Conflict("Invoice " + i.Number + " is already paid.")
	case InvoiceVoid:
		return apperror.Conflict("Invoice " + i.Number + " was cancelled, so it can't be paid.")
	}
	return nil
}

// readOnlyAt is when the invoice, a debt, makes the company read-only.
func (i Invoice) readOnlyAt() time.Time { return i.DueAt.AddDate(0, 0, GraceDays) }

// InvoiceNumber is the number of the nth invoice of a year. The platform counts them, so no
// two companies' are the same.
func InvoiceNumber(year int, n int32) string { return fmt.Sprintf("INV-%d-%05d", year, n) }

// PayReference is what a payer quotes to pay an invoice from a phone: its number's digits
// (INV-2026-00012 is 202600012), which are easy to key in.
func PayReference(number string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, number)
}

// NumberOf reads the invoice's number in a reference that a payer quoted: the number
// (INV-2026-00012), its digits (202600012), or the digits without the zeros in the middle
// (202612). It is "" for anything else.
func NumberOf(reference string) string {
	const year, shortest = 4, 5 // the digits of a year, and of the shortest reference
	said := strings.ToUpper(strings.Join(strings.Fields(reference), ""))
	digits := strings.ReplaceAll(strings.TrimPrefix(said, "INV"), "-", "")
	if len(digits) < shortest || strings.Trim(digits, "0123456789") != "" {
		return ""
	}
	n := strings.TrimLeft(digits[year:], "0")
	if n == "" {
		return ""
	}
	return "INV-" + digits[:year] + "-" + strings.Repeat("0", max(5-len(n), 0)) + n
}

// Money writes an amount in birr: "ETB 2,875.00".
func Money(santim int64) string { return "ETB " + payments.FormatETB(santim) }
