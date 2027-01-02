package app

import (
	"slices"

	"github.com/kiflet/backend/internal/modules/billing/domain"
	"github.com/kiflet/backend/pkg/payments"
)

// Providers are the mobile-money ways to pay, in the order that they are offered.
type Providers []payments.Provider

// Find is a provider, by its code.
func (p Providers) Find(code string) (payments.Provider, bool) {
	for _, one := range p {
		if one.Code() == code {
			return one, true
		}
	}
	return nil, false
}

// Label is what people call a way of paying.
func (p Providers) Label(code string) string {
	if one, ok := p.Find(code); ok {
		return one.Label()
	}
	if code == domain.Bank {
		return "Bank transfer"
	}
	return code
}

// inWords is a way of paying within a sentence.
func (p Providers) inWords(code string) string {
	if one, ok := p.Find(code); ok {
		return one.Label()
	}
	return "bank transfer"
}

// asked are the codes of the ones that can be asked how a payment went.
func (p Providers) asked() []string {
	var out []string
	for _, one := range p {
		if _, ok := one.(payments.Querier); ok {
			out = append(out, one.Code())
		}
	}
	return out
}

// Mock says whether any of them only pretends to take money.
func (p Providers) Mock() bool { return slices.ContainsFunc(p, payments.Provider.Mock) }
