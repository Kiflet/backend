package shipments

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/text"
)

func TestPiecesText(t *testing.T) {
	for _, c := range []struct {
		pieces *int32
		unit   *string
		want   string
	}{{new(int32(152)), new("bales"), "152 bales"}, {new(int32(152)), nil, "152"}, {nil, new("bales"), ""}} {
		if got := PiecesText(c.pieces, c.unit); got != c.want {
			t.Errorf("PiecesText(%v, %v) = %q, want %q", c.pieces, c.unit, got, c.want)
		}
	}
}

// TestAsJSON: every field is sent, null for what a load doesn't have, since a
// company's systems read them all.
func TestAsJSON(t *testing.T) {
	bare := Shipment{ID: uuid.New(), TrackingNumber: "ET-1", Status: domain.StatusPending, Priority: domain.PriorityNormal}
	raw, err := json.Marshal(AsJSON(bare, "https://kiflet.example", text.English))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"status":{"code":"pending","label":"Pending"}`, `"status_reason":null`, `"receiver":null`, `"driver_id":null`,
		`"planned_pickup":null`, `"lat":null`, `"weight_kg":0`, `"receipt_confirmed":false`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("without %s: %s", want, raw)
		}
	}
	full := bare
	full.ConsigneeName, full.ConsigneePhone = new("Lakeside"), new("0913220011")
	full.CargoWeight, full.CargoPieces, full.CargoUnit = new(4000.0), new(int32(80)), new("bags")
	got := AsJSON(full, "https://kiflet.example", text.Amharic)
	if *got.Receiver != (PartyJSON{"Lakeside", "0913220011"}) || got.Cargo != (CargoJSON{WeightKg: 4000, Pieces: 80, Unit: "bags"}) ||
		got.Status.Label != text.Label(text.Amharic, text.Office, text.KindStatus, domain.StatusPending) {
		t.Errorf("in Amharic: %+v", got)
	}
	e := NewEventJSON(text.English, "status_changed", "", domain.StatusDelayed, "")
	if e.FromStatus != nil || e.ToStatus.Label != "Delayed" || e.Reason != nil {
		t.Errorf("an entry of its history: %+v", e)
	}
}
