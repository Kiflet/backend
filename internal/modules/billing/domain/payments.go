package domain

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// The states of a payment.
const (
	PaymentPending  = "pending"
	PaymentPaid     = "paid"
	PaymentFailed   = "failed"
	PaymentExpired  = "expired"
	PaymentRefunded = "refunded"
)

// PaymentStates are a payment's states.
var PaymentStates = []string{PaymentPending, PaymentPaid, PaymentFailed, PaymentExpired, PaymentRefunded}

// Bank is the provider of a bank transfer that the operator recorded.
const Bank = "bank"

// How long a payment is waited for.
const (
	// PromptLasts is how long a payer has to finish at the provider's checkout. A payment
	// that is late still counts.
	PromptLasts = 30 * time.Minute
	// A payment that the provider hasn't reported on is asked about from AskAfter it
	// started, every AskEvery, until AskUntil after it, in case the report was lost.
	AskAfter = time.Minute
	AskEvery = 2 * time.Minute
	AskUntil = 2 * time.Hour
)

// Payment is money that arrived for an invoice, or a try at paying it.
type Payment struct {
	ID uuid.UUID
	// Company is whose it is, and CompanyName what that is called now; no ID for one that
	// was deleted.
	Company       *uuid.UUID
	CompanyName   string
	InvoiceID     uuid.UUID
	InvoiceNumber string
	Provider      string
	// Reference is ours, or a bank transfer's; ProviderRef is the provider's own.
	Reference   string
	ProviderRef *string
	// Payer is the phone that paid.
	Payer  *string
	Amount int64
	Status string
	Note   *string
	// RefundDue is money that has to be sent back.
	RefundDue   bool
	CreatedAt   time.Time
	CompletedAt *time.Time
}

// Waits says whether the provider may still report that the payment was made: one that
// arrives after its checkout has expired still counts.
func (p Payment) Waits() bool { return p.Status == PaymentPending || p.Status == PaymentExpired }

// NewReference is our reference for a try at paying, which the provider echoes back. It
// can't be guessed.
func NewReference() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "PAY-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// ProviderReference is our reference for money that a provider took on its own, which its
// transaction names.
func ProviderReference(provider, transaction string) string {
	return strings.ToUpper(provider) + "-" + transaction
}

// TransferReference reads the reference of a bank transfer as the operator typed it.
// missing is what to say when there is none.
func TransferReference(typed, missing string) (string, error) {
	const longest = 60
	ref := strings.ToUpper(strings.Join(strings.Fields(typed), ""))
	if ref == "" {
		return "", apperror.Invalid("reference", missing)
	}
	if len(ref) > longest {
		return "", apperror.Invalid("reference", "That reference is too long.")
	}
	return ref, nil
}

// TransferPrefix goes before a bank transfer's reference.
const TransferPrefix = "BANK-"

// Why money has to be sent back, as it is kept with the payment.

// WrongAmount is why when it isn't what the invoice asks for.
func WrongAmount(paid int64, i Invoice) string {
	return fmt.Sprintf("%s was paid, but invoice %s asks for %s, so it will be refunded.",
		Money(paid), i.Number, Money(i.Total))
}

// NotOwed is why when the invoice isn't open any more.
func NotOwed(i Invoice) string {
	if i.Status == InvoiceVoid {
		return "Invoice " + i.Number + " was cancelled before this payment arrived, so it will be refunded."
	}
	return "Invoice " + i.Number + " was already paid, so this payment will be refunded."
}

// CompanyGone is why when the company was deleted while the money was on its way.
const CompanyGone = "The company was deleted before this payment arrived, so it will be refunded."
