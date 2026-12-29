package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// TestStrict: a body that a company's own system sends says what is wrong with
// it, and is otherwise read as any other.
func TestStrict(t *testing.T) {
	for name, c := range map[string]struct {
		into       any
		body, says string // says is empty for a body that is only no JSON
	}{
		"a booking":           {&ShipmentBooking{}, `{"intructions":"x"}`, `"intructions"`},
		"a place in it":       {&ShipmentBooking{}, `{"origin":{"town":"Adama"}}`, `"town"`},
		"a change":            {&ShipmentChange{}, `{"status":"delivered"}`, `"status"`},
		"a change's driver":   {&ShipmentChange{}, `{"driver_id":"x"}`, "/assign"},
		"a change's vehicle":  {&ShipmentChange{}, `{"vehicle_id":"x"}`, "/assign"},
		"who takes it":        {&AssignShipmentJSONRequestBody{}, `{"driver":"x"}`, `"driver"`},
		"why it is cancelled": {&CancelShipmentJSONRequestBody{}, `{"because":"x"}`, `"because"`},
		"a booking's type":    {&ShipmentBooking{}, `{"customer":"Hana"}`, ""},
		"a change that isn't": {&ShipmentChange{}, `[]`, ""},
	} {
		err := json.Unmarshal([]byte(c.body), c.into)
		refused, said := apperror.As(err)
		if err == nil || said != (c.says != "") || said && !strings.Contains(refused.Message, c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
	var change ShipmentChange
	if err := json.Unmarshal([]byte(`{"receiver":null,"instructions":"Call first"}`), &change); err != nil ||
		!change.Receiver.Set || change.Receiver.Value != nil || change.PlannedPickup.Set || *change.Instructions != "Call first" {
		t.Errorf("a change: %+v, %v", change, err)
	}
	var who AssignShipmentJSONRequestBody
	if err := json.Unmarshal([]byte(`{"driver_id":"x"}`), &who); err != nil || *who.DriverId != "x" || who.VehicleId != nil {
		t.Errorf("who takes it: %+v, %v", who, err)
	}
}
