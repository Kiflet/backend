package api

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// The bodies that a company's own systems send are read strictly: a field the
// API doesn't have is refused, since a misspelt one would otherwise be a booking
// without it.

// UnmarshalJSON is json.Unmarshaler's.
func (b *ShipmentBooking) UnmarshalJSON(raw []byte) error {
	type fields ShipmentBooking
	return strictly(raw, (*fields)(b))
}

// UnmarshalJSON is json.Unmarshaler's. A change that names a driver is told
// where to send it: a booking can, and an integration tries the same here.
func (c *ShipmentChange) UnmarshalJSON(raw []byte) error {
	type fields ShipmentChange
	in := struct {
		*fields
		DriverID  string `json:"driver_id"`
		VehicleID string `json:"vehicle_id"`
	}{fields: (*fields)(c)}
	if err := strictly(raw, &in); err != nil {
		return err
	}
	if in.DriverID != "" || in.VehicleID != "" {
		return apperror.Invalid("driver_id", "Change the driver or vehicle with POST /shipments/{ref}/assign.")
	}
	return nil
}

// UnmarshalJSON is json.Unmarshaler's.
func (b *AssignShipmentJSONRequestBody) UnmarshalJSON(raw []byte) error {
	return strictly(raw, (*AssignShipmentJSONBody)(b))
}

// UnmarshalJSON is json.Unmarshaler's.
func (b *CancelShipmentJSONRequestBody) UnmarshalJSON(raw []byte) error {
	return strictly(raw, (*CancelShipmentJSONBody)(b))
}

// strictly reads raw into v, refusing a field that v doesn't have.
func strictly(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	err := d.Decode(v)
	if err == nil {
		return nil
	}
	if field, unknown := strings.CutPrefix(err.Error(), "json: unknown field "); unknown {
		return apperror.Invalid("", "The request has a field the API doesn't know: "+field+".")
	}
	return err
}
