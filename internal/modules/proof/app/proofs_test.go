package app

import (
	"errors"
	"io"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestDeliveries(t *testing.T) {
	p, by := onTheWay()
	accepted, held := uuid.New(), uuid.New()
	p.finds["ListProofs"] = []any{
		store.ListProofsRow{
			ID: accepted, Status: proof.Accepted, RecipientName: "Hana", RecipientPhone: new("0911223344"), DeliveryNotes: new("Gate 4"),
			RecordedAt: now.Add(-time.Hour), SyncedAt: &now, HasSignature: true, Photos: []int32{1, 3}, Latitude: 8.5, Longitude: 39.2,
			LocationVerified: new(false), LocationMismatchMeters: new(4200.0), LocationReason: new("met_elsewhere"), DriverName: new("Abebe"),
		},
		store.ListProofsRow{
			ID: held, Status: proof.Dismissed, RecipientName: "Sara", RecordedAt: now, SyncedAt: &now,
			HeldReason: new("cancelled"), ReviewedAt: &now, ReviewerName: new("Almaz"),
		},
	}
	want := []proof.Delivery{
		{
			ID: accepted, State: proof.Accepted, Driver: new("Abebe"), ReceivedBy: "Hana", ReceivedByPhone: new("0911223344"),
			Notes: "Gate 4", RecordedAt: now.Add(-time.Hour), SyncedAt: &now, Signed: true, Photos: []int{1, 3},
			At: &proof.Place{Lat: 8.5, Lng: 39.2}, Verified: new(false), DistanceM: new(4200.0), AwayBecause: new("met_elsewhere"),
		},
		{
			ID: held, State: proof.Dismissed, ReceivedBy: "Sara", RecordedAt: now, Photos: []int{},
			HeldBecause: "cancelled", ReviewedAt: &now, ReviewedBy: new("Almaz"),
		},
	}
	got, err := p.proofs().Deliveries(t.Context(), by.TenantID, p.load.ID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v\nwant %+v", got, err, want)
	}
	if one, err := p.proofs().Accepted(t.Context(), by.TenantID, p.load.ID); err != nil || one == nil || one.ID != accepted {
		t.Errorf("the accepted one is %+v, %v", one, err)
	}

	for name, found := range map[string][]any{"none": nil, "only one to review": p.finds["ListProofs"][1:]} {
		p.finds["ListProofs"] = found
		if one, err := p.proofs().Accepted(t.Context(), by.TenantID, p.load.ID); err != nil || one != nil {
			t.Errorf("%s: the accepted one is %+v, %v", name, one, err)
		}
	}
	p.fails["ListProofs"] = errDown
	if _, err := p.proofs().Accepted(t.Context(), by.TenantID, p.load.ID); !errors.Is(err, errDown) {
		t.Errorf("a lost connection is %v", err)
	}
}

func TestCountHeld(t *testing.T) {
	p, by := onTheWay()
	p.finds["CountHeldProofs"] = []any{struct{ N int64 }{2}}
	if n, err := p.proofs().CountHeld(t.Context(), p, by.TenantID, p.load.ID); err != nil || n != 2 {
		t.Errorf("%d, %v", n, err)
	}
	p.fails["CountHeldProofs"] = errDown
	if _, err := p.proofs().CountHeld(t.Context(), p, by.TenantID, p.load.ID); !errors.Is(err, errDown) {
		t.Errorf("a lost connection is %v", err)
	}
}

func TestRecipients(t *testing.T) {
	p, by := onTheWay()
	for _, name := range []string{"Hana", "Sara", "Ruth"} {
		p.finds["ListRecentRecipients"] = append(p.finds["ListRecentRecipients"], store.ListRecentRecipientsRow{ReceiverPhone: "0911223344", RecipientName: name})
	}
	p.finds["ListRecentRecipients"] = append(p.finds["ListRecentRecipients"], store.ListRecentRecipientsRow{ReceiverPhone: "0922334455", RecipientName: "Abel"})
	phones := []string{"0911223344", "0922334455", "0933445566"}
	got, err := p.proofs().Recipients(t.Context(), p, by.TenantID, phones, 2)
	want := map[string][]string{"0911223344": {"Hana", "Sara"}, "0922334455": {"Abel"}}
	if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("%v, %v; want %v", got, err, want)
	}
	p.fails["ListRecentRecipients"] = errDown
	if _, err := p.proofs().Recipients(t.Context(), p, by.TenantID, phones, 2); !errors.Is(err, errDown) {
		t.Errorf("a lost connection is %v", err)
	}
}

func TestPicture(t *testing.T) {
	p, by := onTheWay()
	p.stored = map[string]string{"a.jpg": "a photo", "a.svg": "<svg/>"}
	id := uuid.New()
	for key, contentType := range map[string]string{"a.jpg": "image/jpeg", "a.svg": "image/svg+xml"} {
		p.finds["GetPicture"] = []any{store.GetPictureRow{StorageKey: key, ContentType: "image/jpeg"}}
		got, err := p.proofs().Picture(t.Context(), by.TenantID, p.load.ID, id, 3)
		if err != nil || got.ContentType != contentType {
			t.Fatalf("%s: a %s, %v", key, got.ContentType, err)
		}
		if content, err := io.ReadAll(got.Content); err != nil || string(content) != p.stored[key] {
			t.Errorf("%s: %q, %v", key, content, err)
		}
	}
	if asked := p.gave["GetPicture"][0]; !slices.Equal(asked, []any{by.TenantID, p.load.ID, id, int16(3)}) {
		t.Errorf("asked for %v", asked)
	}

	refused := func(what string, n int, want string) {
		t.Helper()
		_, err := p.proofs().Picture(t.Context(), by.TenantID, p.load.ID, id, n)
		if want == "" && !errors.Is(err, errDown) || want != "" && (!apperror.IsNotFound(err) || err.Error() != want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	refused("before the signature", -1, "File not found.")
	refused("after the last photo", 4, "File not found.")
	clear(p.stored)
	refused("lost from storage", 0, "Not found.")
	p.fails["Download"] = errDown
	refused("storage down", 0, "")
	p.finds["GetPicture"] = nil
	refused("no such picture", 0, "File not found.")
	p.fails["GetPicture"] = errDown
	refused("a lost connection", 0, "")
}
