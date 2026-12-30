package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestMoney(t *testing.T) {
	for santim, want := range map[int64]string{
		0: "ETB 0.00", 50: "ETB 0.50", 287_500: "ETB 2,875.00", 1_035_000_000: "ETB 10,350,000.00",
	} {
		same(t, "an amount", Money(santim), want)
	}
}

func TestInvoiceNumbers(t *testing.T) {
	same(t, "the 12th of a year", InvoiceNumber(2026, 12), "INV-2026-00012")
	same(t, "past 99999", InvoiceNumber(2026, 123456), "INV-2026-123456")
	same(t, "its reference", PayReference("INV-2026-00012"), "202600012")
	// What a payer may key in.
	for typed, want := range map[string]string{
		"202600012":      "INV-2026-00012",
		"INV-2026-00012": "INV-2026-00012",
		"inv 2026 00012": "INV-2026-00012",
		"2026-12":        "INV-2026-00012",
		"202612":         "INV-2026-00012",
		"2026123456":     "INV-2026-123456",
		"":               "",
		"2026":           "",
		"202600000":      "",
		"INV-2026-0001A": "",
		"PAY-ABCDEF":     "",
		"2026/00012":     "",
	} {
		same(t, "the reference "+typed, NumberOf(typed), want)
	}
}

func TestTotals(t *testing.T) {
	d := Draft{Lines: []Line{line("A plan", 1, 250_000), line("Texts", 30, 50)}}
	subtotal, vat, total := d.Totals()
	if subtotal != 251_500 || vat != 37_725 || total != 289_225 {
		t.Errorf("subtotal %d, VAT %d, total %d", subtotal, vat, total)
	}
}

func TestInvoiceState(t *testing.T) {
	for _, c := range []struct {
		status string
		due    time.Duration
		want   string
	}{
		{InvoiceOpen, time.Hour, InvoiceOpen},
		{InvoiceOpen, -time.Hour, InvoiceOverdue},
		{InvoicePaid, -time.Hour, InvoicePaid},
		{InvoiceVoid, -time.Hour, InvoiceVoid},
	} {
		same(t, c.status, Invoice{Status: c.status, DueAt: now.Add(c.due)}.State(now), c.want)
	}
	for _, kind := range InvoiceKinds {
		same(t, "whether one for a "+kind+" lapses", Invoice{Kind: kind}.Lapses(), kind == ForPlan || kind == ForUpgrade)
	}
}

func TestPayable(t *testing.T) {
	if err := (Invoice{Status: InvoiceOpen}).Payable(); err != nil {
		t.Error("an open invoice is refused:", err)
	}
	refused(t, "a paid one", Invoice{Number: "INV-1", Status: InvoicePaid}.Payable(), "conflict",
		"Invoice INV-1 is already paid.")
	refused(t, "a cancelled one", Invoice{Number: "INV-1", Status: InvoiceVoid}.Payable(), "conflict",
		"Invoice INV-1 was cancelled, so it can't be paid.")
}

func TestReferences(t *testing.T) {
	a, b := NewReference(), NewReference()
	if a == b || !strings.HasPrefix(a, "PAY-") || len(a) != len("PAY-")+13 {
		t.Errorf("references for payments: %s and %s", a, b)
	}
	same(t, "a provider's transaction", ProviderReference("cbebirr", "CB42"), "CBEBIRR-CB42")
	got, err := TransferReference("  ft 2612 abc ", "Enter it.")
	if err != nil || got != "FT2612ABC" {
		t.Errorf("a transfer's: %q, %v", got, err)
	}
	for typed, said := range map[string]string{
		" ": "Enter it.", strings.Repeat("x", 61): "That reference is too long.",
	} {
		_, err := TransferReference(typed, "Enter it.")
		if e, ok := apperror.As(err); !ok || e.Field != "reference" || e.Message != said {
			t.Errorf("%q: %v, want %q", typed, err, said)
		}
	}
}

func TestPaymentWaits(t *testing.T) {
	for _, status := range PaymentStates {
		same(t, status, Payment{Status: status}.Waits(), status == PaymentPending || status == PaymentExpired)
	}
}

func TestWhyMoneyGoesBack(t *testing.T) {
	i := Invoice{Number: "INV-1", Status: InvoicePaid, Total: 287_500}
	same(t, "the wrong amount", WrongAmount(100, i),
		"ETB 1.00 was paid, but invoice INV-1 asks for ETB 2,875.00, so it will be refunded.")
	same(t, "paid already", NotOwed(i), "Invoice INV-1 was already paid, so this payment will be refunded.")
	i.Status = InvoiceVoid
	same(t, "cancelled", NotOwed(i), "Invoice INV-1 was cancelled before this payment arrived, so it will be refunded.")
}
