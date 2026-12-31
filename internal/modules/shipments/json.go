package shipments

import (
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/text"
)

// JSON is a shipment as the API sends it and webhooks with it, so that an
// integration reads the same fields from both. api/openapi/v1.yaml describes
// it, and a test in internal/http/server holds the two together.
type JSON struct {
	ID             uuid.UUID `json:"id"`
	TrackingNumber string    `json:"tracking_number"`
	Status         CodeJSON  `json:"status"`
	StatusReason   *CodeJSON `json:"status_reason"`
	Priority       CodeJSON  `json:"priority"`
	// Actions are the API's operations that the shipment allows now.
	Actions []string `json:"actions"`
	// Version is raised by every change; it is the ETag, for If-Match.
	Version           int32      `json:"version"`
	Origin            PlaceJSON  `json:"origin"`
	Destination       PlaceJSON  `json:"destination"`
	Customer          PartyJSON  `json:"customer"`
	Receiver          *PartyJSON `json:"receiver"`
	Cargo             CargoJSON  `json:"cargo"`
	Instructions      string     `json:"instructions"`
	DriverID          *uuid.UUID `json:"driver_id"`
	VehicleID         *uuid.UUID `json:"vehicle_id"`
	PlannedPickup     *time.Time `json:"planned_pickup"`
	EstimatedDelivery *time.Time `json:"estimated_delivery"`
	PickedUpAt        *time.Time `json:"picked_up_at"`
	DeliveredAt       *time.Time `json:"delivered_at"`
	ReceiptConfirmed  bool       `json:"receipt_confirmed"`
	TrackingURL       string     `json:"tracking_url"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// CodeJSON is a code with its words for the office, in the reader's language
// (docs/architecture.md, section 11, "Codes and their words"). A client acts on
// the code and shows the label; a code it doesn't know, it shows by its label.
type CodeJSON struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// PlaceJSON is an origin or a destination.
type PlaceJSON struct {
	City    string   `json:"city"`
	Address string   `json:"address"`
	Lat     *float64 `json:"lat"`
	Lng     *float64 `json:"lng"`
}

// PartyJSON is a customer or a receiver.
type PartyJSON struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// CargoJSON is what is carried.
type CargoJSON struct {
	Description string  `json:"description"`
	WeightKg    float64 `json:"weight_kg"`
	// ValueSantim is what the cargo is worth, in santim; 0 when not given.
	ValueSantim int64 `json:"value_santim"`
	// Pieces is how many pieces the load is, 0 when not counted, and Unit what
	// they are ("bales").
	Pieces int    `json:"pieces"`
	Unit   string `json:"unit"`
}

// EventJSON is one entry of a shipment's history.
type EventJSON struct {
	Type       string    `json:"type"`
	FromStatus *CodeJSON `json:"from_status"`
	ToStatus   *CodeJSON `json:"to_status"`
	Reason     *CodeJSON `json:"reason"`
	Note       string    `json:"note"`
	Source     string    `json:"source"`
	Actor      string    `json:"actor"`
	Lat        *float64  `json:"lat"`
	Lng        *float64  `json:"lng"`
	At         time.Time `json:"at"`
}

// NewEventJSON is an entry of a shipment's history, its codes with their words
// in lang; each is empty when the entry has none.
func NewEventJSON(lang, kind, from, to, reason string) EventJSON {
	return EventJSON{
		Type:       kind,
		FromStatus: codeOrNil(lang, text.KindStatus, from),
		ToStatus:   codeOrNil(lang, text.KindStatus, to),
		Reason:     codeOrNil(lang, text.KindReason, reason),
	}
}

func codeOf(lang, kind, code string) CodeJSON {
	return CodeJSON{Code: code, Label: text.Label(lang, text.Office, kind, code)}
}

// codeOrNil is codeOf, or nil for no code.
func codeOrNil(lang, kind, code string) *CodeJSON {
	if code == "" {
		return nil
	}
	return new(codeOf(lang, kind, code))
}

// AsJSON is a shipment as the API sends it, with its codes' words in lang. site
// is the public address, which the tracking page is under.
func AsJSON(s Shipment, site, lang string) JSON {
	out := JSON{
		ID:             s.ID,
		TrackingNumber: s.TrackingNumber,
		Status:         codeOf(lang, text.KindStatus, s.Status),
		StatusReason:   codeOrNil(lang, text.KindReason, valueOf(s.StatusReason)),
		Priority:       codeOf(lang, text.KindPriority, s.Priority),
		Actions:        slices.DeleteFunc(domain.Actions(s.Status), notInTheAPI),
		Version:        s.Version,
		Origin: PlaceJSON{
			City: valueOf(s.OriginCity), Address: s.OriginAddress, Lat: s.OriginLat, Lng: s.OriginLng,
		},
		Destination: PlaceJSON{
			City: valueOf(s.DestinationCity), Address: s.DestinationAddress,
			Lat: s.DestinationLat, Lng: s.DestinationLng,
		},
		Customer: PartyJSON{Name: s.CustomerName, Phone: s.CustomerPhone},
		Cargo: CargoJSON{
			Description: valueOf(s.CargoDescription), WeightKg: valueOf(s.CargoWeight), ValueSantim: s.CargoValueSantim,
			Pieces: int(valueOf(s.CargoPieces)), Unit: valueOf(s.CargoUnit),
		},
		Instructions:      valueOf(s.SpecialInstructions),
		DriverID:          s.DriverID,
		VehicleID:         s.VehicleID,
		PlannedPickup:     inUTC(s.PlannedPickupAt),
		EstimatedDelivery: inUTC(s.EstimatedDelivery),
		PickedUpAt:        inUTC(s.PickedUpAt),
		DeliveredAt:       inUTC(s.ActualDelivery),
		ReceiptConfirmed:  s.CustomerConfirmedAt != nil,
		TrackingURL:       site + "/track/" + s.TrackingNumber,
		CreatedAt:         s.CreatedAt.UTC(),
		UpdatedAt:         s.UpdatedAt.UTC(),
	}
	if s.ConsigneePhone != nil {
		out.Receiver = &PartyJSON{Name: valueOf(s.ConsigneeName), Phone: *s.ConsigneePhone}
	}
	return out
}

// notInTheAPI are the actions that the public API has no operation for: a
// cancelled shipment is reopened on the dashboard.
func notInTheAPI(action string) bool { return action == domain.ActionReopen }

// PiecesText is a count of pieces as people write it ("152 bales"); empty when
// they weren't counted.
func PiecesText(pieces *int32, unit *string) string {
	if valueOf(pieces) <= 0 {
		return ""
	}
	count := strconv.Itoa(int(*pieces))
	if valueOf(unit) == "" {
		return count
	}
	return count + " " + *unit
}

func inUTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

// valueOf is what p points to, or the zero value.
func valueOf[T any](p *T) T {
	if p == nil {
		return *new(T)
	}
	return *p
}
