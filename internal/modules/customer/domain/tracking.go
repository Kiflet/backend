package domain

import (
	"math"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
)

// Tracking is what anyone with a load's tracking number may see of it (FR-036). It
// names no person, and says only roughly where the truck is.
type Tracking struct {
	TrackingNumber string
	// Language is the one that the words are in.
	Language     string
	Status       string
	CompanyName  string
	CompanyPhone string
	Origin       Town
	Destination  Town
	ETA          *time.Time
	DeliveredAt  *time.Time
	Late         bool
	// Seen is where the truck was last seen, if it is on the road.
	Seen *Position
	// KmLeft is roughly how far it has still to go by road, 0 when that isn't
	// known.
	KmLeft  int
	Steps   []Step
	Updates []Update
	// Confirmed says that the receiver has confirmed the delivery, and
	// ConfirmByText that they are texted a link to do so.
	Confirmed     bool
	ConfirmByText bool
}

// Town is where a load starts or goes. Its coordinates are the town's own, never the
// customer's gate, and nil for a town that we don't know.
type Town struct {
	Name     string
	Lat, Lng *float64
}

// Position is roughly where a truck is.
type Position struct {
	Near     string // "near Adama", "45 km from Adama", "on the road"
	Lat, Lng float64
	At       time.Time
}

// Track is a load of company's as its tracking page shows it now, before anything is
// known of its trip. Its words are in lang or, unless that is a language we have, in
// the one that the company writes to its customers in.
func Track(load shipments.Shipment, company tenancy.Company, lang string, now time.Time) *Tracking {
	if !text.Valid(lang) {
		lang = company.CustomerLanguage
	}
	return &Tracking{
		TrackingNumber: load.TrackingNumber, Language: lang, Status: load.Status,
		CompanyName: company.Name, CompanyPhone: company.ContactPhone,
		Origin:      townOf(load.OriginCity, load.OriginAddress),
		Destination: townOf(load.DestinationCity, load.DestinationAddress),
		ETA:         load.EstimatedDelivery, DeliveredAt: load.ActualDelivery,
		Late:      load.EstimatedDelivery != nil && !shipments.IsFinal(load.Status) && now.After(*load.EstimatedDelivery),
		Steps:     stepsTo(load.Status, lang),
		Confirmed: load.CustomerConfirmedAt != nil, ConfirmByText: company.SMSOnDelivered,
	}
}

func townOf(city *string, address string) Town {
	town := Town{Name: shipments.Place(city, address)}
	if city == nil {
		return town
	}
	if known, ok := geo.Lookup(*city); ok {
		town.Lat, town.Lng = &known.Lat, &known.Lng
	}
	return town
}

// SeenAt adds where the truck was last seen: to a twentieth of a degree, which is
// about 5 km, with the nearest town.
func (t *Tracking) SeenAt(lat, lng float64, at time.Time) {
	t.Seen = &Position{Lat: roughly(lat), Lng: roughly(lng), At: at}
	switch town, away := geo.Nearest(lat, lng); {
	case away < 10_000:
		t.Seen.Near = text.T(t.Language, "place.near", town.Name)
	case away < 80_000:
		t.Seen.Near = text.T(t.Language, "place.km_from", int(math.Round(away/1000)), town.Name)
	default:
		t.Seen.Near = text.T(t.Language, "place.on_road")
	}
	if to := t.Destination; to.Lat != nil {
		t.KmLeft = int(math.Round(geo.RoadKM(lat, lng, *to.Lat, *to.Lng)))
	}
}

func roughly(degrees float64) float64 { return math.Round(degrees*20) / 20 }

// Step is a stage of a load's progress.
type Step struct {
	Code    string
	Label   string
	Done    bool
	Current bool
	// At is when it was reached, if it was.
	At *time.Time
}

// stages are the codes of the steps, in order.
var stages = [...]string{"booked", "preparing", "on_the_way", "arrived", "delivered"}

// Where each stage is in stages.
const (
	booked = iota
	preparing
	onTheWay
	arrived
	delivered
	nowhere = -1
)

// stageOf is the stage that a load with a status is at; a cancelled one is at none.
func stageOf(status string) int {
	switch status {
	case shipments.StatusPending:
		return booked
	case shipments.StatusAssigned:
		return preparing
	case shipments.StatusInTransit, shipments.StatusDelayed, shipments.StatusIssue:
		return onTheWay
	case shipments.StatusArrived:
		return arrived
	case shipments.StatusDelivered:
		return delivered
	default:
		return nowhere
	}
}

func stepsTo(status, lang string) []Step {
	at := stageOf(status)
	steps := make([]Step, len(stages))
	for i, code := range stages {
		steps[i] = Step{Code: code, Label: text.T(lang, "step."+code), Done: i <= at, Current: i == at}
	}
	return steps
}

// Update is a line of a load's public history. Code is what happened: "booked",
// "assigned", "confirmed", or the status that it moved to.
type Update struct {
	At     time.Time
	Code   string
	Label  string
	Detail string
}

// Tell adds what has happened to the load, the oldest first, and says when each step
// was reached: the first time, for one that has gone back and forth.
func (t *Tracking) Tell(history []shipments.PublicEvent) {
	for _, e := range history {
		update, reached, told := t.update(e)
		if !told {
			continue
		}
		t.Updates = append(t.Updates, update)
		if reached != nowhere && t.Steps[reached].Done && t.Steps[reached].At == nil {
			t.Steps[reached].At = &update.At
		}
	}
}

// update is an entry of the history in the customer's words, with the stage that it
// began; not told of an entry that isn't for them.
func (t *Tracking) update(e shipments.PublicEvent) (u Update, reached int, told bool) {
	switch e.EventType {
	case "created":
		return t.said(e, "booked"), booked, true
	case "assigned":
		return t.said(e, "assigned"), preparing, true
	case "customer_confirmed":
		return t.said(e, "confirmed"), nowhere, true
	case "status_changed", "status_updated":
		u = t.moved(e)
		return u, begunBy(u.Code), true
	default:
		return Update{}, nowhere, false
	}
}

// begunBy is the stage that a move to a status begins. A delay or a problem on the way
// isn't the start of the journey.
func begunBy(status string) int {
	switch status {
	case shipments.StatusInTransit, shipments.StatusArrived, shipments.StatusDelivered:
		return stageOf(status)
	default:
		return nowhere
	}
}

func (t *Tracking) said(e shipments.PublicEvent, code string) Update {
	return Update{At: e.OccurredAt, Code: code, Label: text.T(t.Language, "event."+code)}
}

// moved is a move to a status: why, when it is a delay, and near which town.
func (t *Tracking) moved(e shipments.PublicEvent) Update {
	u := Update{At: e.OccurredAt, Code: valueOf(e.ToStatus)}
	u.Label = text.Status(t.Language, u.Code)
	var about []string
	if u.Code == shipments.StatusDelayed && e.Reason != nil {
		about = append(about, text.Reason(t.Language, *e.Reason))
	}
	if u.Code == shipments.StatusCancelled {
		about = append(about, text.T(t.Language, "event.contact", t.CompanyName))
	}
	// Where a load was delivered is the customer's own address.
	if e.Latitude != nil && e.Longitude != nil && u.Code != shipments.StatusDelivered {
		if town, away := geo.Nearest(*e.Latitude, *e.Longitude); away < 50_000 {
			about = append(about, text.T(t.Language, "place.near", town.Name))
		}
	}
	u.Detail = strings.Join(about, " · ")
	return u
}
