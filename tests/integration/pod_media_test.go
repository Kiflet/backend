//go:build integration

package integration

import (
	"crypto/md5" //nolint:gosec // the checksum pod_media keeps
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
)

// TestDeliveryMediaRecorded (FR-020, FR-021; audit D6): each stored file of
// a delivery is a row of pod_media, the signature at 0 and the photos after
// it, with the size and MD5 of what was stored, and the pages serve them
// from there.
func TestDeliveryMediaRecorded(t *testing.T) {
	e := newEnv(t)
	office := e.company("Media Freight")
	driverID, phone, pin := office.addDriver("Kebede Alemu")
	shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	for _, st := range []string{"in_transit", "arrived"} {
		if r := d.status(clientID(), shipmentID, st); !r.Ok {
			t.Fatalf("%s rejected: %+v", st, r)
		}
	}
	dest, _ := geo.Lookup("Adama")
	if r := d.pod(api.SyncPOD{ShipmentId: shipmentID, RecipientName: "Tigist Haile", Lat: &dest.Lat, Lng: &dest.Lng,
		Photos: []string{photoJPEG(t), photoJPEG(t)}}); !r.Ok {
		t.Fatalf("proof of delivery: %+v", r)
	}

	rows, err := pool.Query(t.Context(), `
		SELECT m.position, m.kind, m.content_type, m.size_bytes, m.md5
		FROM pod_media m JOIN proof_of_deliveries p ON p.tenant_id = m.tenant_id AND p.id = m.pod_id
		WHERE p.shipment_id = $1 ORDER BY m.position`, shipmentID)
	if err != nil {
		t.Fatal(err)
	}
	type file struct {
		position          int16
		kind, contentType string
		size              int64
		md5               string
	}
	var files []file
	for rows.Next() {
		var f file
		if err := rows.Scan(&f.position, &f.kind, &f.contentType, &f.size, &f.md5); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []struct{ kind, contentType string }{{"signature", "image/png"}, {"photo", "image/jpeg"}, {"photo", "image/jpeg"}}
	if len(files) != len(want) {
		t.Fatalf("%d files recorded, want %d: %+v", len(files), len(want), files)
	}
	for i, f := range files {
		if int(f.position) != i || f.kind != want[i].kind || f.contentType != want[i].contentType {
			t.Errorf("file %d: %+v, want %s %s", i, f, want[i].kind, want[i].contentType)
		}
		// What the office opens is what was recorded.
		opened := office.proofPicture(shipmentID, i)
		sum := md5.Sum(opened) //nolint:gosec // a checksum
		if int64(len(opened)) != f.size || hex.EncodeToString(sum[:]) != f.md5 {
			t.Errorf("file %d opened: %d bytes, md5 %x; recorded %d bytes, %s", i, len(opened), sum, f.size, f.md5)
		}
	}
	last := office.overview(shipmentID).Proof.Media[2].Url
	office.refused("a photo that isn't there", http.StatusNotFound, "not_found", "GET", strings.TrimSuffix(last, "2")+"3", nil, nil)
	e.company("Nosy Freight").refused("another company's photo", http.StatusNotFound, "not_found", "GET", last, nil, nil)
}
