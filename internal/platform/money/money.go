// Package money reads and writes amounts where people type birr. Everywhere
// inside, money is whole santim (docs/architecture.md, section 5).
package money

import (
	"strings"

	"github.com/kiflet/backend/pkg/payments"
)

// Parse reads an amount of birr as a person types it ("2,875.50", "-100", at
// most two decimals) as santim. Empty is 0.
func Parse(birr string) (int64, error) {
	birr = strings.ReplaceAll(strings.TrimSpace(birr), ",", "")
	if birr == "" {
		return 0, nil
	}
	amount, negative := strings.CutPrefix(birr, "-")
	santim, err := payments.ParseDecimal(amount)
	if negative {
		santim = -santim
	}
	return santim, err
}

// Text writes santim as Parse reads it, for a form: "2875.50", "-100.00", or ""
// for none.
func Text(santim int64) string {
	switch {
	case santim == 0:
		return ""
	case santim < 0:
		return "-" + payments.Decimal(-santim)
	default:
		return payments.Decimal(santim)
	}
}
