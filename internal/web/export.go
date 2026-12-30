package web

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/money"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
)

func (s *Server) sendExport(w http.ResponseWriter, r *http.Request, ex *service.Export) {
	name := fmt.Sprintf("%s-data-%s.zip", fileSlug(strings.ToLower(ex.Company.Name)), ex.At.In(s.cfg.Timezone).Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	err := s.writeExport(r.Context(), zw, ex, principal(r).Name)
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		// The download has started, so it can only be cut off: the browser
		// then reports it failed rather than saving a broken file.
		s.log.ErrorContext(r.Context(), "data export", logger.Err(err))
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) writeExport(ctx context.Context, zw *zip.Writer, ex *service.Export, by string) error {
	loc := s.cfg.Timezone
	ts := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.In(loc).Format("2006-01-02 15:04")
	}
	yesNo := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	coord := func(f *float64) string {
		if f == nil {
			return ""
		}
		return strconv.FormatFloat(*f, 'f', 6, 64)
	}
	// Each delivery's files sit under its shipment, numbered when a
	// shipment has more than one proof of delivery.
	type file struct{ key, name string }
	var media []file
	seen := map[string]int{}
	podFiles := make([][]string, len(ex.PODs))
	for i, pod := range ex.PODs {
		seen[pod.TrackingNumber]++
		dir := "deliveries/" + fileSlug(pod.TrackingNumber) + "/"
		if n := seen[pod.TrackingNumber]; n > 1 {
			dir += strconv.Itoa(n) + "-"
		}
		add := func(key, name string) {
			if key != "" {
				media = append(media, file{key, dir + name + path.Ext(key)})
				podFiles[i] = append(podFiles[i], dir+name+path.Ext(key))
			}
		}
		add(pod.SignatureKey, "signature")
		for j, k := range pod.PhotoKeys {
			add(k, fmt.Sprintf("photo-%d", j+1))
		}
	}

	// Each document sits under its shipment, numbered so two of the same
	// name don't collide.
	docFiles := make([]string, len(ex.Documents))
	for i, d := range ex.Documents {
		ext := path.Ext(d.StorageKey)
		docFiles[i] = fmt.Sprintf("documents/%s/%d-%s%s", fileSlug(d.TrackingNumber), i+1, fileSlug(strings.TrimSuffix(d.Name, path.Ext(d.Name))), ext)
		media = append(media, file{d.StorageKey, docFiles[i]})
	}

	readme := fmt.Sprintf(`%s: everything %s holds
Downloaded %s by %s.

shipments.csv    every shipment (%d)
events.csv       what happened to each shipment, in order (%d)
deliveries.csv   proofs of delivery (%d); their signatures and photos are in deliveries/
people.csv       drivers and office staff (%d)
vehicles.csv     vehicles (%d)
documents.csv    documents kept with shipments (%d); the files are in documents/
charges.csv      what customers were charged, line by line (%d)

Times are in %s.

Shipments that finished more than %d days ago no longer hold their customer's
or recipient's details, signatures, photos or documents: they are removed once the
keeping period is over. Those shipments say "Former customer". People who
left and whose details were removed are listed as "Former driver" or "Former
staff member".

A shipment's GPS route is kept for 90 days and is not in this file: download
it from the shipment's page while it is kept.
`, ex.Company.Name, s.cfg.AppName, ex.At.In(loc).Format("2 January 2006 at 15:04"), by,
		len(ex.Shipments), len(ex.Events), len(ex.PODs), len(ex.People), len(ex.Vehicles), len(ex.Documents), len(ex.Charges),
		loc.String(), int(s.svc.Data.RetainShipments().Hours()/24))
	if err := writeZipFile(zw, "README.txt", strings.NewReader(readme)); err != nil {
		return err
	}

	err := writeCSV(zw, "shipments.csv", []string{
		"Tracking number", "Status", "Reason", "Priority", "Booked", "Planned pickup", "Picked up", "Due", "Delivered",
		"From city", "From address", "To city", "To address", "Customer", "Customer phone", "Receiver", "Receiver phone",
		"Cargo", "Pieces", "Weight (kg)", "Value (ETB)", "Instructions", "Driver", "Vehicle",
		"Customer confirmed", "Customer feedback", "Details removed",
	}, len(ex.Shipments), func(i int) []string {
		sh := ex.Shipments[i]
		return []string{
			sh.TrackingNumber, model.StatusLabel(sh.Status), reasonText(sh.StatusReason), sh.Priority,
			ts(database.OrNull(sh.CreatedAt)), ts(sh.PlannedPickupAt), ts(sh.PickedUpAt), ts(sh.EstimatedDelivery), ts(sh.ActualDelivery),
			sh.OriginCity, spreadsheet.Text(sh.OriginAddress), sh.DestinationCity, spreadsheet.Text(sh.DestinationAddress),
			spreadsheet.Text(sh.CustomerName), spreadsheet.Text(sh.CustomerPhone), spreadsheet.Text(sh.ConsigneeName), spreadsheet.Text(sh.ConsigneePhone),
			spreadsheet.Text(sh.CargoDescription), spreadsheet.Text(pieces(sh.CargoPieces, sh.CargoUnit)), spreadsheet.Number(sh.CargoWeightKg), money.Text(sh.CargoValueSantim), spreadsheet.Text(sh.SpecialInstructions),
			spreadsheet.Text(sh.DriverName), sh.VehiclePlate,
			ts(sh.CustomerConfirmedAt), spreadsheet.Text(sh.CustomerFeedback), ts(sh.AnonymisedAt),
		}
	})
	if err != nil {
		return err
	}
	err = writeCSV(zw, "events.csv", []string{
		"Tracking number", "Time", "Event", "From status", "To status", "Reason", "Note", "By", "Source", "Latitude", "Longitude",
	}, len(ex.Events), func(i int) []string {
		e := ex.Events[i]
		return []string{
			e.TrackingNumber, ts(database.OrNull(e.OccurredAt)), strings.ReplaceAll(e.EventType, "_", " "),
			statusText(e.FromStatus), statusText(e.ToStatus), reasonText(e.Reason), spreadsheet.Text(e.Note),
			spreadsheet.Text(e.ActorName), e.Source, coord(e.Latitude), coord(e.Longitude),
		}
	})
	if err != nil {
		return err
	}
	err = writeCSV(zw, "deliveries.csv", []string{
		"Tracking number", "Status", "Delivered", "Received by the office", "Recipient", "Recipient phone", "Driver",
		"Latitude", "Longitude", "At the drop-off", "Metres from the drop-off", "Reason away from the drop-off", "Notes", "Files",
	}, len(ex.PODs), func(i int) []string {
		pod := ex.PODs[i]
		lat, lng, near := "", "", ""
		if pod.Latitude != 0 || pod.Longitude != 0 {
			lat, lng = coord(&pod.Latitude), coord(&pod.Longitude)
		}
		if pod.LocationVerified != nil {
			near = yesNo(*pod.LocationVerified)
		}
		return []string{
			pod.TrackingNumber, pod.Status, ts(database.OrNull(pod.RecordedAt)), ts(pod.SyncedAt), spreadsheet.Text(pod.RecipientName), spreadsheet.Text(pod.RecipientPhone),
			spreadsheet.Text(pod.DriverName), lat, lng, near, spreadsheet.Number(pod.MismatchMeters), reasonText(pod.LocationReason),
			spreadsheet.Text(pod.DeliveryNotes), strings.Join(podFiles[i], " "),
		}
	})
	if err != nil {
		return err
	}
	err = writeCSV(zw, "people.csv", []string{
		"Name", "Role", "Phone", "Email", "Active", "Vehicle", "Licence valid to", "Added", "Last sign-in", "Details removed",
	}, len(ex.People), func(i int) []string {
		u := ex.People[i]
		return []string{
			spreadsheet.Text(u.FullName), model.RoleLabel(u.Role), u.Phone, spreadsheet.Text(u.Email), yesNo(u.IsActive), u.VehiclePlate,
			formDay(u.LicenceExpiresOn), ts(database.OrNull(u.CreatedAt)), ts(u.LastLoginAt), ts(u.AnonymisedAt),
		}
	})
	if err != nil {
		return err
	}
	err = writeCSV(zw, "vehicles.csv", []string{"Plate", "Type", "Capacity (kg)", "Active", "Insurance valid to", "Inspection due", "Added"}, len(ex.Vehicles), func(i int) []string {
		v := ex.Vehicles[i]
		return []string{v.PlateNumber, text.Label(text.English, text.Office, text.KindVehicleType, deref(v.VehicleType)), spreadsheet.Number(v.CapacityKg), yesNo(v.IsActive),
			formDay(v.InsuranceExpiresOn), formDay(v.InspectionDueOn), ts(database.OrNull(v.CreatedAt))}
	})
	if err != nil {
		return err
	}

	err = writeCSV(zw, "documents.csv", []string{"Tracking number", "Kind", "Name", "Size (bytes)", "Added by", "Added", "File"}, len(ex.Documents), func(i int) []string {
		d := ex.Documents[i]
		return []string{d.TrackingNumber, domain.DocumentKindLabel(d.Kind), spreadsheet.Text(d.Name), strconv.Itoa(int(d.SizeBytes)), spreadsheet.Text(d.UploadedByName), ts(database.OrNull(d.CreatedAt)), docFiles[i]}
	})
	if err != nil {
		return err
	}
	err = writeCSV(zw, "charges.csv", []string{"Tracking number", "Item", "Amount (ETB)", "Added"}, len(ex.Charges), func(i int) []string {
		c := ex.Charges[i]
		return []string{c.TrackingNumber, spreadsheet.Text(c.Description), money.Text(c.AmountSantim), ts(database.OrNull(c.CreatedAt))}
	})
	if err != nil {
		return err
	}

	for _, f := range media {
		rc, _, err := s.svc.Media.Open(ctx, f.key)
		if err != nil {
			// A file lost from storage shouldn't cost the company the rest.
			s.log.WarnContext(ctx, "export: stored file missing", logger.Err(err), slog.String("key", f.key))
			continue
		}
		err = writeZipFile(zw, f.name, rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeZipFile(zw *zip.Writer, name string, body io.Reader) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, body)
	return err
}

func statusText(code string) string {
	if code == "" {
		return ""
	}
	return model.StatusLabel(code)
}

func reasonText(code string) string {
	if code == "" {
		return ""
	}
	return model.ReasonLabel(code)
}

// fileSlug makes a name safe for a file name: ASCII letters, digits and
// dashes.
func fileSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range name {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "company"
	}
	return out
}

// formDay is a date as a date input holds it.
func formDay(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format(time.DateOnly)
}
