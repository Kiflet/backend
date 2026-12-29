package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// Record keeps what happened to a load in its history, and publishes it to the
// modules that react to it, in tx. sh is the load as it is after it. It says
// whether that is news: false for what a device has sent before.
func (s Service) Record(
	ctx context.Context, tx *database.Tx, by identity.Actor, sh shipments.Shipment, happened shipments.Change,
) (bool, error) {
	id, err := addEvent(ctx, tx, by, sh, happened)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fields, _ := happened.Details["fields"].([]string)
	return true, s.bus.Publish(ctx, tx, events.Event{
		Type: "shipment." + happened.Type, TenantID: sh.TenantID,
		Payload: shipments.Changed{
			ShipmentID: sh.ID.String(), TrackingNumber: sh.TrackingNumber, Status: sh.Status,
			Type: happened.Type, FromStatus: happened.From, ToStatus: happened.To, Reason: happened.Reason,
			DriverID: idText(happened.DriverID), ActorID: idText(by.UserID), Source: by.Source,
			Lat: happened.Lat, Lng: happened.Lng, OccurredAt: happened.OccurredAt,
			LoadDriverID: idText(database.OrZero(sh.DriverID)), PreviousDriverID: idText(happened.PreviousDriverID),
			NewDriver: happened.NewDriver, VisibleToDriver: happened.VisibleToDriver, Fields: fields,
			EventID: id, Shipment: sh, Actor: by, Change: happened,
		},
	})
}

// addEvent writes the history's row. There are no rows for one that is there
// already.
func addEvent(
	ctx context.Context, tx *database.Tx, by identity.Actor, sh shipments.Shipment, happened shipments.Change,
) (uuid.UUID, error) {
	var details []byte
	if len(happened.Details) > 0 {
		var err error
		if details, err = json.Marshal(happened.Details); err != nil {
			return uuid.Nil, fmt.Errorf("the details of %s: %w", happened.Type, err)
		}
	}
	row, err := store.New(tx).CreateShipmentEvent(ctx, store.CreateShipmentEventParams{
		TenantID:         sh.TenantID,
		ShipmentID:       sh.ID,
		EventType:        happened.Type,
		FromStatus:       database.OrNull(happened.From),
		ToStatus:         database.OrNull(happened.To),
		DriverID:         database.OrNull(happened.DriverID),
		PreviousDriverID: database.OrNull(happened.PreviousDriverID),
		ActorID:          database.OrNull(by.UserID),
		ActorName:        by.Name,
		Source:           by.Source,
		Note:             database.OrNull(happened.Note),
		Reason:           database.OrNull(happened.Reason),
		Latitude:         happened.Lat,
		Longitude:        happened.Lng,
		VisibleToDriver:  happened.VisibleToDriver,
		Public:           happened.Public,
		Details:          details,
		ClientID:         database.OrNull(happened.ClientID),
		OccurredAt:       happened.OccurredAt,
	})
	return row.ID, err
}

// idText is an ID as text: empty for none.
func idText(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}
