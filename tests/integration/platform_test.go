//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
)

// TestHistoryIsAppendOnly: the audit log and the shipment timeline can't be
// changed or emptied, and signing out is recorded (AC-042.1, AC-042.5).
func TestHistoryIsAppendOnly(t *testing.T) {
	e := newEnv(t)
	office := e.company("Ledger Lines")
	id, _ := office.book("Addis Ababa", "Adama", "")
	for _, sql := range []string{
		`UPDATE audit_logs SET action = 'nothing' WHERE tenant_id = $1`,
		`DELETE FROM audit_logs WHERE tenant_id = $1`,
		`UPDATE shipment_events SET note = 'rewritten' WHERE tenant_id = $1`,
		`DELETE FROM shipment_events WHERE tenant_id = $1`,
	} {
		_, err := pool.Exec(context.Background(), sql, office.tenant())
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %v, want it refused", sql, err)
		}
	}
	if _, err := pool.Exec(context.Background(), `TRUNCATE shipment_events`); err == nil {
		t.Error("the shipment timeline could be emptied")
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM shipment_events WHERE shipment_id = $1`, id); n == 0 {
		t.Error("the booking left no history")
	}

	office.call(http.StatusOK, "DELETE", "/api/v1/session", nil, nil)
	ip := scalar[string](t, `SELECT COALESCE(a.ip_address, '') FROM audit_logs a JOIN users u ON u.id = a.user_id
		WHERE u.email = $1 AND a.action = 'logout'`, office.email)
	if ip == "" {
		t.Error("signing out was recorded without the address it came from")
	}
}

// TestExportHoldsEverything: an administrator downloads the company's data
// as one ZIP, with the delivery photos, and nothing of other companies'
// (AC-041.5).
func TestExportHoldsEverything(t *testing.T) {
	e := newEnv(t)
	office := e.company("Export Express")
	_, otherTracking := e.company("Someone Else Transport").book("Addis Ababa", "Hawassa", "")
	driverID, phone, pin := office.addDriver("Hirut Assefa")
	id, tracking := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.Ok {
		t.Fatalf("depart: %+v", r)
	}
	if r := d.pod(api.SyncPOD{ShipmentId: id, RecipientName: "Almaz Kebede", Photos: []string{photoJPEG(t)}}); !r.Ok {
		t.Fatalf("POD: %+v", r)
	}

	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{
		"plate": "3-B21456 AA", "type": "light_truck", "capacity_kg": 5000, "inspection_due_on": "2027-03-01",
	}, nil)

	files := office.export()
	for _, name := range []string{"README.txt", "shipments.csv", "events.csv", "deliveries.csv", "people.csv", "vehicles.csv",
		"deliveries/" + tracking + "/signature.png", "deliveries/" + tracking + "/photo-1.jpg"} {
		if files[name] == nil {
			t.Errorf("the export has no %s", name)
		}
	}
	key := scalar[string](t, `SELECT signature_url FROM proof_of_deliveries WHERE shipment_id = $1`, id)
	stored, err := os.ReadFile(filepath.Join(e.files, key))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, files["deliveries/"+tracking+"/signature.png"]) {
		t.Error("the exported signature isn't the stored one")
	}
	shipments := readCSV(t, files["shipments.csv"])
	if len(shipments) != 2 || shipments[1][0] != tracking || shipments[1][13] != "Abyssinia Traders" {
		t.Errorf("shipments.csv: %v", shipments)
	}
	if bytes.Contains(files["shipments.csv"], []byte(otherTracking)) {
		t.Error("the export holds another company's shipment")
	}
	deliveries := readCSV(t, files["deliveries.csv"])
	if len(deliveries) != 2 || deliveries[1][4] != "Almaz Kebede" || !strings.Contains(deliveries[1][13], "photo-1.jpg") {
		t.Errorf("deliveries.csv: %v", deliveries)
	}
	if !bytes.Contains(files["people.csv"], []byte("Hirut Assefa")) {
		t.Error("people.csv doesn't list the driver")
	}
	if v := readCSV(t, files["vehicles.csv"]); len(v) != 2 || !slices.Equal(v[1][:6], []string{"3-B21456 AA", "Light truck (up to 7 t)", "5000", "yes", "", "2027-03-01"}) {
		t.Errorf("vehicles.csv: %v", v)
	}
}

// TestRetentionRemovesOldCustomerDetails: a year after a shipment finished,
// its customer's and recipient's details and the photos go; what reports
// count stays (AC-041.2 to AC-041.4).
func TestRetentionRemovesOldCustomerDetails(t *testing.T) {
	e := newEnv(t)
	office := e.company("Archive Haulage")
	driverID, phone, pin := office.addDriver("Bekele Girma")
	oldID, _ := office.book("Addis Ababa", "Adama", driverID)
	recentID, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	for _, id := range []string{oldID, recentID} {
		if r := d.status(clientID(), id, "in_transit"); !r.Ok {
			t.Fatalf("depart: %+v", r)
		}
		if r := d.pod(api.SyncPOD{ShipmentId: id, RecipientName: "Almaz Kebede", RecipientPhone: "0911223344",
			Notes: "Left with the guard", Photos: []string{photoJPEG(t)}}); !r.Ok {
			t.Fatalf("POD: %+v", r)
		}
	}
	if n := len(storedFiles(t, e.files)); n != 4 {
		t.Fatalf("%d stored files, want a signature and a photo for each delivery", n)
	}
	exec(t, `UPDATE shipments SET actual_delivery = NOW() - INTERVAL '400 days', status_changed_at = NOW() - INTERVAL '400 days',
		updated_at = NOW() - INTERVAL '400 days' WHERE id = $1`, oldID)

	if err := e.svc.Jobs.Retention(everyone); err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, `SELECT customer_name || '|' || customer_phone || '|' || destination_address || '|' || destination_city || '|' || status
		FROM shipments WHERE id = $1 AND anonymised_at IS NOT NULL`, oldID); got != "Former customer|||Adama|delivered" {
		t.Errorf("old shipment: %q, want the customer gone and the route kept", got)
	}
	if got := scalar[string](t, `SELECT recipient_name || '|' || COALESCE(recipient_phone, '') || '|' || COALESCE(signature_url, '') || '|' ||
		COALESCE(delivery_notes, '') || '|' || cardinality(photo_urls) FROM proof_of_deliveries WHERE shipment_id = $1`, oldID); got != "Removed||||0" {
		t.Errorf("old delivery: %q, want the recipient, signature, notes and photos gone", got)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM pod_media m JOIN proof_of_deliveries p ON p.tenant_id = m.tenant_id AND p.id = m.pod_id WHERE p.shipment_id = $1`, oldID); n != 0 {
		t.Errorf("old delivery: %d files still recorded", n)
	}
	if files := storedFiles(t, e.files); len(files) != 2 || !strings.Contains(strings.Join(files, " "), recentID) {
		t.Errorf("stored files %v, want only the recent delivery's", files)
	}
	if got := scalar[string](t, `SELECT customer_name FROM shipments WHERE id = $1 AND anonymised_at IS NULL`, recentID); got != "Abyssinia Traders" {
		t.Errorf("recent shipment's customer: %q", got)
	}
	// Reports still count it.
	if n := scalar[int64](t, `SELECT COUNT(*) FROM shipments WHERE tenant_id = $1 AND status = 'delivered'`, office.tenant()); n != 2 {
		t.Errorf("%d delivered shipments, want 2", n)
	}
	if o := office.overview(oldID); o.DetailsRemovedAt == nil || o.Shipment.Customer.Name != "Former customer" {
		t.Errorf("the old shipment: removed %v, for %+v", o.DetailsRemovedAt, o.Shipment.Customer)
	}
	if n, err := e.svc.Data.AnonymiseFinished(everyone, time.Now().Add(-365*24*time.Hour)); err != nil || n != 0 {
		t.Errorf("second run: %d shipments, %v; want nothing left to do", n, err)
	}
}

// TestRemovePersonDetails: an administrator removes what identifies a
// driver who has left; their deliveries and history stay (AC-041.6).
func TestRemovePersonDetails(t *testing.T) {
	e := newEnv(t)
	office := e.company("Turnover Trucking")
	driverID, phone, pin := office.addDriver("Getachew Lemma")
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.Ok {
		t.Fatalf("depart: %+v", r)
	}
	if r := d.pod(api.SyncPOD{ShipmentId: id, RecipientName: "Almaz Kebede"}); !r.Ok {
		t.Fatalf("POD: %+v", r)
	}
	driver := "/api/v1/drivers/" + driverID
	office.call(http.StatusOK, "POST", driver+"/reset", nil, nil) // texts a temporary PIN
	office.refusedSaying("Deactivate", http.StatusConflict, "POST", driver+"/anonymise", nil)
	office.call(http.StatusOK, "POST", driver+"/active", fields{"active": false}, nil)
	office.call(http.StatusOK, "POST", driver+"/anonymise", nil, nil)

	if got := scalar[string](t, `SELECT full_name || '|' || COALESCE(phone, '') || '|' || (pin_hash IS NULL)::text FROM users WHERE id = $1`, driverID); got != "Former driver||true" {
		t.Errorf("the driver is now %q", got)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM shipment_events WHERE actor_id = $1 AND actor_name <> 'Former driver'`, driverID); n != 0 {
		t.Errorf("%d history entries still name the driver", n)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM sms_messages WHERE phone = $1`, phone); n != 0 {
		t.Errorf("%d texts to the driver's phone kept", n)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM proof_of_deliveries WHERE shipment_id = $1 AND driver_id = $2`, id, driverID); n != 1 {
		t.Error("the delivery is no longer credited to the driver")
	}
	if d := office.overview(id).Driver; d == nil || d.Name != "Former driver" || d.Phone != nil {
		t.Errorf("the load's driver after the removal: %+v", d)
	}
	if code := e.api("POST", "/api/v1/driver/login", "", map[string]string{"phone": phone, "pin": "4826", "device_id": "x"}, nil); code == http.StatusOK {
		t.Error("the driver can still sign in")
	}
	office.refusedSaying("removed", http.StatusConflict, "POST", driver+"/active", fields{"active": true})
	office.refusedSaying("already", http.StatusConflict, "POST", driver+"/anonymise", nil)
	// The number is free for someone new.
	office.call(http.StatusCreated, "POST", "/api/v1/drivers", fields{"full_name": "New Driver", "phone": phone}, nil)
	if n := scalar[int64](t, `SELECT COUNT(*) FROM audit_logs WHERE action = 'user_anonymised' AND entity_id = $1`, driverID); n != 1 {
		t.Errorf("%d audit entries for the removal, want 1", n)
	}
}

// TestDeleteCompany: the platform admin deletes a company and everything it
// holds; its invoices stay for the accounts (AC-049.3).
func TestDeleteCompany(t *testing.T) {
	e := newEnv(t)
	op := e.operator()
	gone := e.subscribed("Closing Freight", "starter", op)
	gone.confirmEmail()
	upgrade := gone.choose("business", "monthly")
	_, prompt := gone.startPayment(upgrade)
	driverID, phone, pin := gone.addDriver("Abebe Kebede")
	id, _ := gone.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.Ok {
		t.Fatalf("depart: %+v", r)
	}
	if r := d.pod(api.SyncPOD{ShipmentId: id, RecipientName: "Almaz Kebede", Photos: []string{photoJPEG(t)}}); !r.Ok {
		t.Fatalf("POD: %+v", r)
	}
	gone.uploadDocument(id, "Waybill.pdf", "waybill", pdf)
	// A photo uploaded for a delivery not yet sent.
	photo, _ := uploadFiles(t)
	var prepared tickets
	e.api(http.MethodPost, "/api/v1/driver/uploads", d.token, map[string]any{"files": []api.UploadFile{describe("photo", photo)}}, &prepared)
	if len(prepared.Uploads) != 1 {
		t.Fatalf("prepare an upload: %+v", prepared)
	}
	if st, body := put(t, prepared.Uploads[0], photo, nil); st != http.StatusNoContent {
		t.Fatalf("upload: %d %s", st, body)
	}
	stays := e.company("Staying Logistics")
	kept, _ := stays.book("Addis Ababa", "Bahir Dar", "")
	goneID := gone.tenant()
	paid := scalar[string](t, `SELECT id::text FROM invoices WHERE tenant_id = $1 AND status = 'paid'`, goneID)

	companies := platformPath + "/companies/"
	number := scalar[string](t, `SELECT number FROM invoices WHERE id = $1`, paid)
	if c := read[api.PlatformCompany](op, companies+goneID); c.Name != "Closing Freight" || !slices.ContainsFunc(c.Invoices, func(i api.InvoiceSummary) bool { return i.Number == number }) {
		t.Errorf("the company, with invoice %s: %+v", number, c)
	}
	op.invalid("the name typed wrong", "confirm", "POST", companies+goneID+"/delete", fields{"confirm": "closing freight"})
	op.refusedSaying("the platform's own account", http.StatusBadRequest, "POST", companies+op.tenant()+"/delete", fields{"confirm": "Platform Operations"})
	stays.refused("a company admin deleting a company", http.StatusForbidden, "forbidden", "POST", companies+goneID+"/delete", nil, fields{"confirm": "Closing Freight"})
	if n := scalar[int64](t, `SELECT COUNT(*) FROM tenants WHERE id = $1`, goneID); n != 1 {
		t.Fatal("the company went before it was confirmed")
	}
	op.call(http.StatusOK, "POST", companies+goneID+"/delete", fields{"confirm": " Closing Freight "}, nil)
	for _, sql := range []string{
		`SELECT COUNT(*) FROM tenants WHERE id = $1`,
		`SELECT COUNT(*) FROM users WHERE tenant_id = $1`,
		`SELECT COUNT(*) FROM shipments WHERE tenant_id = $1`,
		`SELECT COUNT(*) FROM shipment_events WHERE tenant_id = $1`,
		`SELECT COUNT(*) FROM proof_of_deliveries WHERE tenant_id = $1`,
		`SELECT COUNT(*) FROM audit_logs WHERE tenant_id = $1`,
		`SELECT COUNT(*) FROM uploads WHERE tenant_id = $1`,
	} {
		if n := scalar[int64](t, sql, goneID); n != 0 {
			t.Errorf("%s: %d left", sql, n)
		}
	}

	if got := scalar[string](t, `SELECT status FROM invoices WHERE id = $1 AND tenant_id IS NULL`, paid); got != "paid" {
		t.Errorf("the paid invoice is %q", got)
	}
	if got := scalar[string](t, `SELECT status FROM invoices WHERE id = $1 AND tenant_id IS NULL`, upgrade); got != "void" {
		t.Errorf("the open invoice is %q, want cancelled", got)
	}
	if n := scalar[int64](t, `SELECT COUNT(*) FROM audit_logs WHERE action = 'tenant_deleted' AND entity_id = $1 AND tenant_id = $2
		AND new_value->>'name' = 'Closing Freight'`, goneID, op.tenant()); n != 1 {
		t.Errorf("%d records of the deletion, want 1", n)
	}
	if got := read[api.PlatformBilling](op, platformPath+"/billing").Payments; !slices.ContainsFunc(got, func(p api.PlatformPayment) bool { return p.Company.Name == "Closing Freight" && p.Company.Id == nil }) {
		t.Errorf("the platform's billing lost the deleted company's payments: %+v", got)
	}
	if got := read[api.PlatformAuditPage](op, platformPath+"/audit?action=tenant_deleted").Entries; len(got) == 0 || got[0].Entry.Subject == nil || orEmpty(got[0].Entry.Subject.Name) != "Closing Freight" {
		t.Errorf("the audit log doesn't show the deletion: %+v", got)
	}
	gone.refused("the deleted company's admin", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
	deadline := time.Now().Add(5 * time.Second)
	for len(storedFiles(t, e.files)) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if files := storedFiles(t, e.files); len(files) != 0 {
		t.Errorf("files left behind, uploads and documents among them: %v", files)
	}
	if !stays.lists("", kept) {
		t.Error("the other company lost its shipment")
	}

	// Money that was on its way is set aside for a refund.
	e.answer(prompt, "approve")
	if !scalar[bool](t, `SELECT status = 'paid' AND refund_due FROM payments WHERE reference = $1`, strings.TrimPrefix(prompt, "/dev/payments/")) {
		t.Error("a payment for the deleted company isn't marked for a refund")
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// photoJPEG is a small photo as a data URL, as the driver app sends it.
func photoJPEG(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func readCSV(t *testing.T, b []byte) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
