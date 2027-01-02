package domain

import (
	"slices"
	"strings"
	"time"
)

// Company is a company as the platform's operator sees it (FR-049): what it pays for and
// owes, and how much it does.
type Company struct {
	Account
	Phone *string
	// Debt is the oldest invoice that it owes; nil for none.
	Debt *Debt
	Work Work
}

// Work is how much a company does with the product.
type Work struct {
	// Drivers and Staff are its people who can sign in.
	Drivers int
	Staff   int
	// Booked are the loads of the last 30 days, and LastBooked when the latest of all was;
	// nil for none.
	Booked     int
	LastBooked *time.Time
}

// Standing is where the company is with paying.
func (c Company) Standing(now time.Time) Standing { return StandingOf(c.Paying(c.Debt), now) }

// The things that the operator can do about a company.
const (
	CanExtendTrial   = "extend_trial"
	CanOffer         = "offer"
	CanWithdrawOffer = "withdraw_offer"
	CanSuspend       = "suspend"
	CanRestore       = "restore"
	CanDelete        = "delete"
)

// Actions are what the operator can do about the company now.
func (c Company) Actions() []string {
	var can []string
	if c.OnTrial() {
		can = append(can, CanExtendTrial)
	}
	can = append(can, CanOffer)
	if c.Offer != nil && c.Plan != Enterprise {
		can = append(can, CanWithdrawOffer)
	}
	if c.Active {
		can = append(can, CanSuspend)
	} else {
		can = append(can, CanRestore)
	}
	return append(can, CanDelete)
}

// mentions says whether part, in small letters, is in what the company is known by: its
// name, city, phone, email or TIN.
func (c Company) mentions(part string) bool {
	known := []string{c.Name, c.City}
	for _, v := range []*string{c.Phone, c.Email, c.TIN} {
		known = append(known, orZero(v))
	}
	return slices.ContainsFunc(known, func(v string) bool { return strings.Contains(strings.ToLower(v), part) })
}

// CompanyList are the companies that a search finds, and what all of them do together.
type CompanyList struct {
	Found []Company
	// Companies, Drivers and Booked are of every company, whatever is searched for.
	Companies int
	Drivers   int
	Booked    int
}

// ListCompanies searches for a company; every one is found by "".
func ListCompanies(all []Company, search string) CompanyList {
	list := CompanyList{Companies: len(all)}
	part := strings.ToLower(strings.TrimSpace(search))
	for _, c := range all {
		list.Drivers += c.Work.Drivers
		list.Booked += c.Work.Booked
		if c.mentions(part) {
			list.Found = append(list.Found, c)
		}
	}
	return list
}
