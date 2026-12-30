package domain

import (
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
)

// Delivery is what the receiver of a load sees through the link texted with it.
type Delivery struct {
	TrackingNumber string
	// Language is the one that the company writes to its customers in.
	Language     string
	Status       string
	CompanyName  string
	CompanyPhone string
	Origin       string
	Destination  string
	Cargo        string
	DeliveredAt  *time.Time
	// Proof is nil for a load that was delivered without one.
	Proof       *proof.Delivery
	ConfirmedAt *time.Time
	// Problem is what the receiver reported, if anything.
	Problem string
}

// DeliveryOf is a load of company's as its receiver sees it.
func DeliveryOf(load shipments.Shipment, company tenancy.Company, shown *proof.Delivery) *Delivery {
	return &Delivery{
		TrackingNumber: load.TrackingNumber, Language: company.CustomerLanguage, Status: load.Status,
		CompanyName: company.Name, CompanyPhone: company.ContactPhone,
		Origin: valueOf(load.OriginCity), Destination: valueOf(load.DestinationCity),
		Cargo:       valueOf(load.CargoDescription),
		DeliveredAt: load.ActualDelivery, Proof: shown,
		ConfirmedAt: load.CustomerConfirmedAt, Problem: valueOf(load.CustomerFeedback),
	}
}

// Action is an answer that a delivery's link takes.
type Action string

// The actions.
const (
	Confirm       Action = "confirm"
	ReportProblem Action = "report_problem"
)

// Actions are the answers that the delivery takes now. A problem found once it is
// confirmed, with the boxes open, can still be reported.
func (d *Delivery) Actions() []Action {
	switch {
	case d.Status != shipments.StatusDelivered:
		return nil
	case d.ConfirmedAt == nil:
		return []Action{Confirm, ReportProblem}
	default:
		return []Action{ReportProblem}
	}
}

// linkLasts is how long after a delivery its link works, in days.
const linkLasts = 30

// LinkWorks says whether the link texted with a delivery still works.
func LinkWorks(load shipments.Shipment, now time.Time) bool {
	return load.ActualDelivery == nil || !now.After(load.ActualDelivery.Add(linkLasts*24*time.Hour))
}

// Answer is how a load arrived, as its receiver says: in good order, or with the
// problem in Note.
type Answer struct {
	Received bool
	Note     string
}

// maxNote is the most characters kept of what a customer writes.
const maxNote = 1000

// Read is the answer as it is kept. A problem needs words.
func (a Answer) Read() (Answer, error) {
	a.Note = strings.TrimSpace(a.Note)
	if r := []rune(a.Note); len(r) > maxNote {
		a.Note = string(r[:maxNote])
	}
	if !a.Received && a.Note == "" {
		return Answer{}, ErrNoteRequired
	}
	return a, nil
}

// AlreadyIn says whether a load has the answer, as when its link is tapped twice.
func (a Answer) AlreadyIn(load shipments.Shipment) bool {
	if a.Received {
		return load.CustomerConfirmedAt != nil
	}
	return valueOf(load.CustomerFeedback) == a.Note
}

func valueOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
