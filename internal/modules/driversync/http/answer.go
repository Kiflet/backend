package http

import (
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
)

// answerOf is an answer as the app reads it, with the configuration's ETag: when it isn't
// the one that the app holds, the app fetches the configuration again.
func answerOf(a app.Answer, configTag string) api.SyncResponse {
	out := api.SyncResponse{
		ServerTime: a.At, Cursor: a.Cursor, Full: a.Full, More: a.More,
		LocationsStored: a.Stored, ConfigEtag: configTag,
		Results:            make([]api.SyncResult, len(a.Results)),
		Shipments:          make([]api.DriverShipment, len(a.Loads)),
		Removed:            make([]api.RemovedShipment, len(a.Removed)),
		RemovedShipmentIds: []string{},
		Messages:           make([]api.DriverMessage, len(a.Messages)),
	}
	for i, r := range a.Results {
		out.Results[i] = api.SyncResult{ClientId: r.ClientID, Kind: string(r.Kind), Ok: r.Refused == nil}
		if why := r.Refused; why != nil {
			out.Results[i].Code, out.Results[i].Message, out.Results[i].Retry = why.Code, why.Message, why.TryAgain
		}
	}
	for i, l := range a.Loads {
		out.Shipments[i] = loadOf(l)
	}
	for i, r := range a.Removed {
		out.Removed[i] = api.RemovedShipment{Id: r.Load.String(), Reason: r.Reason}
		// Their IDs alone are the PWA's.
		out.RemovedShipmentIds = append(out.RemovedShipmentIds, r.Load.String())
	}
	for _, id := range a.TakenSince {
		out.RemovedShipmentIds = append(out.RemovedShipmentIds, id.String())
	}
	for i, m := range a.Messages {
		out.Messages[i] = api.DriverMessage{
			Id: m.ID.String(), TrackingNumber: m.Number, Text: m.Text, Kind: m.Did, Note: m.Note,
			From: m.From, At: m.At,
		}
		if m.Load != uuid.Nil {
			out.Messages[i].ShipmentId = m.Load.String()
		}
	}
	if p := a.Profile; p != nil {
		out.Driver = new(profileOf(*p))
	}
	return out
}

func loadOf(l domain.Load) api.DriverShipment {
	out := api.DriverShipment{
		Id: l.ID.String(), TrackingNumber: l.TrackingNumber, Ref: shipments.ShortRef(l.TrackingNumber),
		Status: l.Status, StatusReason: database.OrZero(l.StatusReason), Priority: l.Priority,

		OriginCity: database.OrZero(l.OriginCity), OriginAddress: l.OriginAddress,
		OriginLat: l.OriginLat, OriginLng: l.OriginLng,
		DestinationCity: database.OrZero(l.DestinationCity), DestinationAddress: l.DestinationAddress,
		DestinationLat: l.DestinationLat, DestinationLng: l.DestinationLng,
		DestinationPrecise: l.DestinationPrecise, ToleranceM: geo.DeliveryTolerance(l.DestinationPrecise),

		CustomerName: l.CustomerName, CustomerPhone: l.CustomerPhone,
		ConsigneeName: database.OrZero(l.ConsigneeName), ConsigneePhone: database.OrZero(l.ConsigneePhone),
		RecentRecipients: l.SignedBefore,

		Cargo: database.OrZero(l.CargoDescription), WeightKg: database.OrZero(l.CargoWeight),
		Pieces:       shipments.PiecesText(l.CargoPieces, l.CargoUnit),
		Instructions: database.OrZero(l.SpecialInstructions), Vehicle: l.Plate,

		Eta: l.EstimatedDelivery, PlannedPickup: l.PlannedPickupAt, PickedUpAt: l.PickedUpAt,
		DeliveredAt: l.ActualDelivery, CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt,
	}
	if out.RecentRecipients == nil {
		out.RecentRecipients = []string{}
	}
	return out
}

func profileOf(p domain.Profile) api.DriverProfile {
	return api.DriverProfile{
		Id: p.ID, Name: p.Name, Phone: p.Phone, Company: p.Company, Vehicle: p.Vehicle,
		MustChangePin: p.MustChangePIN, SmsNumber: p.SMSNumber, OfficePhone: p.OfficePhone,
		Settings: api.DriverSettings{
			Language:     api.DriverSettingsLanguage(p.Settings.Language),
			BatterySaver: p.Settings.BatterySaver, Vibrate: p.Settings.Vibrate,
		},
	}
}
