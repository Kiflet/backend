package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/text"
)

// CustomerText is one of the texts a load's customers get, by what sends it.
type CustomerText string

// The customers' texts.
const (
	TextBooked     CustomerText = "created"
	TextDispatched CustomerText = "dispatched"
	TextDelayed    CustomerText = "delayed"
	TextArrived    CustomerText = "arrived"
	TextDelivered  CustomerText = "delivered"
	TextCancelled  CustomerText = "cancelled"
)

// CustomerTexts are the customers' texts, in the order a load sends them.
func CustomerTexts() []CustomerText {
	return []CustomerText{TextBooked, TextDispatched, TextDelayed, TextArrived, TextDelivered, TextCancelled}
}

// CustomerTextOf is the text a change to a load sends its customers. It says
// false of a change they aren't told of.
func CustomerTextOf(c shipments.Change) (CustomerText, bool) {
	if c.Type == "created" {
		return TextBooked, true
	}
	if c.Type != "status_changed" {
		return "", false
	}
	switch c.To {
	case shipments.StatusInTransit:
		// Setting off again, after a delay or a problem, is no news.
		return TextDispatched, c.FirstDeparture
	case shipments.StatusDelayed:
		return TextDelayed, true
	case shipments.StatusArrived:
		return TextArrived, true
	case shipments.StatusDelivered:
		return TextDelivered, true
	case shipments.StatusCancelled:
		return TextCancelled, true
	default:
		return "", false
	}
}

// SentBy says whether a company sends this text, which it chooses in its
// settings.
func (t CustomerText) SentBy(c tenancy.Company) bool {
	switch t {
	case TextBooked:
		return c.SMSOnCreated
	case TextDispatched:
		return c.SMSOnDispatched
	case TextDelayed:
		return c.SMSOnDelayed
	case TextArrived:
		return c.SMSOnArrived
	case TextDelivered:
		return c.SMSOnDelivered
	case TextCancelled:
		return c.SMSOnCancelled
	default:
		return false
	}
}

// Wording writes the texts about a load. They are kept short, one part where
// that can be, and always name the company, since the number they come from is
// Kiflet's.
type Wording struct {
	// Site is the address of the pages customers open.
	Site string
	// Number is the one drivers text, if there is one.
	Number   string
	Location *time.Location
	Now      func() time.Time
}

// Told is what a text says to whoever takes delivery, and to the customer who
// booked the load when that is someone else. One that is empty isn't sent.
type Told struct{ Receiver, Booker string }

// Customer writes a text for a load's customers, in the language the company
// chose for them. change is what sends it.
func (w Wording) Customer(
	t CustomerText, company tenancy.Company, load shipments.Shipment, change shipments.Change,
) Told {
	lang := company.CustomerLanguage
	// Every one starts with the company and the load.
	say := func(key string, args ...any) string {
		return text.T(lang, key, append([]any{company.Name, load.TrackingNumber}, args...)...)
	}
	both := func(body string) Told { return Told{Receiver: body, Booker: body} }
	to := shipments.Place(load.DestinationCity, load.DestinationAddress)
	track := w.Site + "/track/" + load.TrackingNumber
	switch t {
	case TextBooked:
		return both(say("sms.created", shipments.Place(load.OriginCity, load.OriginAddress), to, track))
	case TextDispatched:
		expected := ""
		if load.EstimatedDelivery != nil {
			expected = text.T(lang, "sms.eta", w.when(lang, *load.EstimatedDelivery))
		}
		return both(say("sms.on_way", to, expected, track))
	case TextDelayed:
		return both(say("sms.delayed", strings.ToLower(text.Reason(lang, change.Reason)), track))
	case TextArrived:
		// The driver hands over to the receiver, so only they need to know.
		return Told{Receiver: say("sms.arrived", to)}
	case TextDelivered:
		by, at, confirm := "", w.Now(), track
		if change.Recipient != "" {
			by = text.T(lang, "sms.delivered_to", change.Recipient)
		}
		if load.ActualDelivery != nil {
			at = *load.ActualDelivery
		}
		if load.ConfirmToken != nil {
			confirm = w.Site + "/c/" + *load.ConfirmToken
		}
		// Only the receiver can confirm it.
		return Told{
			Receiver: say("sms.delivered", by, w.when(lang, at), confirm),
			Booker:   say("sms.delivered_booker", by, w.when(lang, at), track),
		}
	case TextCancelled:
		questions := ""
		if company.ContactPhone != "" {
			questions = text.T(lang, "sms.questions", company.ContactPhone)
		}
		return both(say("sms.cancelled", questions))
	default:
		return Told{}
	}
}

func (w Wording) when(lang string, at time.Time) string {
	return text.ShortWhen(lang, at.In(w.Location))
}

// Preview is one of the customers' texts in one language, for the settings
// page.
type Preview struct {
	Text       CustomerText
	Language   string
	Body       string
	Characters int
	Parts      int
}

// Previews are the texts customers get in each language, for a sample load
// from the company's town to Dire Dawa, due tomorrow afternoon. They are what a
// real one sends, whether the company sends them or not.
func (w Wording) Previews(company tenancy.Company) []Preview {
	now := w.Now().In(w.Location)
	tomorrow := func(hour int) *time.Time {
		return new(time.Date(now.Year(), now.Month(), now.Day()+1, hour, 0, 0, 0, w.Location))
	}
	load := shipments.Shipment{
		TrackingNumber: "ET-" + now.Format("20060102") + "-7KQ2MZ4RXA",
		OriginCity:     &company.RegionCity, DestinationCity: new("Dire Dawa"),
		EstimatedDelivery: tomorrow(14), ActualDelivery: tomorrow(13),
		ConfirmToken: new(strings.Repeat("7kq2mz", 4)), // as long as a real one
	}
	change := shipments.Change{Reason: "traffic", Recipient: "Abebe"}
	var out []Preview
	for _, t := range CustomerTexts() {
		for _, l := range text.Languages {
			company.CustomerLanguage = l.Code
			body := w.Customer(t, company, load, change).Receiver
			out = append(out, Preview{
				Text: t, Language: l.Code, Body: body, Characters: len([]rune(body)), Parts: int(Parts(body)),
			})
		}
	}
	return out
}

// Drivers' texts are in English, as the office's words are.

// Assigned tells a driver of a load they have been given.
func (w Wording) Assigned(company tenancy.Company, load shipments.Shipment) string {
	ref := shipments.ShortRef(load.TrackingNumber)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: ", company.Name)
	if load.Priority != shipments.PriorityNormal {
		b.WriteString(strings.ToUpper(load.Priority) + " ")
	}
	from := shipments.Place(load.OriginCity, load.OriginAddress)
	to := shipments.Place(load.DestinationCity, load.DestinationAddress)
	fmt.Fprintf(&b, "new shipment %s, %s to %s.", ref, from, to)
	if load.PlannedPickupAt != nil {
		b.WriteString(" Pickup " + w.when(text.English, *load.PlannedPickupAt) + ".")
	}
	b.WriteString(" " + meet(load) + ".")
	if load.CargoDescription != nil {
		b.WriteString(" " + Cut(*load.CargoDescription, 40) + ".")
	}
	if w.Number == "" { // nothing to text, only the app
		b.WriteString(" Open the driver app when you leave.")
	} else {
		fmt.Fprintf(&b, " When you leave, open the driver app or text ET %s 1 to %s.", ref, w.Number)
	}
	return b.String()
}

// HandedOver tells the driver who had a load on the road that it is another's.
func HandedOver(company tenancy.Company, load shipments.Shipment, to string) string {
	return fmt.Sprintf("%s: shipment %s has been handed to %s.",
		company.Name, shipments.ShortRef(load.TrackingNumber), to)
}

// Redirected tells a driver where a load goes now.
func Redirected(company tenancy.Company, load shipments.Shipment) string {
	return fmt.Sprintf("%s: shipment %s now goes to %s. %s.", company.Name, shipments.ShortRef(load.TrackingNumber),
		shipments.Place(load.DestinationCity, load.DestinationAddress), meet(load))
}

// CalledOff tells a driver that a load they had is cancelled, and why.
func CalledOff(company tenancy.Company, load shipments.Shipment, reason string) string {
	to := ""
	if load.DestinationCity != nil {
		to = *load.DestinationCity
	}
	return fmt.Sprintf("%s: shipment %s (%s) is CANCELLED: %s. Do not deliver it; call the office.",
		company.Name, shipments.ShortRef(load.TrackingNumber), to,
		text.Label(text.English, text.Office, text.KindReason, reason))
}

// DestinationMoved says whether a change to a load is a new drop-off. It
// matters enough to text (AC-011.4): the driver may be on the road with the
// app closed.
func DestinationMoved(c shipments.Change) bool {
	fields, _ := c.Details["fields"].([]string)
	return c.Type == "edited" && slices.Contains(fields, "destination")
}

// meet is who the driver is told to look for.
func meet(load shipments.Shipment) string {
	name, phone := shipments.Receiver(load)
	if load.ConsigneePhone != nil {
		return "Deliver to " + name + " " + phone
	}
	return "Customer " + name + " " + phone
}

// Cut is the first n letters of a text, or all of a shorter one.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	letters := []rune(s)
	return string(letters[:min(n, len(letters))])
}

// reasonLength is how much of what a provider says is kept, in letters.
const reasonLength = 300

// Reason is why a message didn't go, in a provider's words, as it is kept: without what
// Postgres refuses to keep as text. One it refused would leave the message as if it were
// still being sent, and it would go again every few minutes for ever.
func Reason(said string) string {
	return Cut(strings.ReplaceAll(strings.ToValidUTF8(said, ""), "\x00", ""), reasonLength)
}
