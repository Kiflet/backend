package http

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/data/app"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/money"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
	"github.com/kiflet/backend/internal/platform/text"
)

// contents are what goes in the ZIP, in its order.
type contents struct {
	readme string
	tables []table
	files  []stored
}

// stored is a file that storage has, and its name in the ZIP.
type stored struct{ key, name string }

// contentsOf lays a company's data out as files. zone is where the company is.
func contentsOf(all app.Export, zone *time.Location) contents {
	in := local{zone}
	deliveries, pictures := in.deliveries(all.Deliveries)
	papers, documents := in.documents(all.Documents)
	return contents{
		tables: []table{
			in.shipments(all.Shipments), in.events(all.Events), deliveries, in.people(all.People),
			in.vehicles(all.Vehicles), papers, in.charges(all.Charges),
		},
		files: append(pictures, documents...),
	}
}

func (h *Handler) readme(all app.Export, by string) string {
	return fmt.Sprintf(`%s: everything %s holds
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
`, all.Company, h.Product, all.At.In(h.Zone).Format("2 January 2006 at 15:04"), by,
		len(all.Shipments), len(all.Events), len(all.Deliveries), len(all.People), len(all.Vehicles),
		len(all.Documents), len(all.Charges), h.Zone, h.KeptDays)
}

// local writes the tables with the times where the company is.
type local struct{ zone *time.Location }

func (l local) time(t time.Time) string { return t.In(l.zone).Format("2006-01-02 15:04") }

// maybe is a time that may not have come.
func (l local) maybe(t *time.Time) string {
	if t == nil {
		return ""
	}
	return l.time(*t)
}

func (l local) shipments(all []store.ExportShipmentsRow) table {
	return table{
		name: "shipments.csv",
		columns: []string{
			"Tracking number", "Status", "Reason", "Priority", "Booked", "Planned pickup", "Picked up", "Due",
			"Delivered", "From city", "From address", "To city", "To address", "Customer", "Customer phone", "Receiver",
			"Receiver phone", "Cargo", "Pieces", "Weight (kg)", "Value (ETB)", "Instructions", "Driver", "Vehicle",
			"Customer confirmed", "Customer feedback", "Details removed",
		},
		rows: each(all, func(s store.ExportShipmentsRow) []string {
			return []string{
				s.TrackingNumber, label(text.KindStatus, s.Status), label(text.KindReason, s.StatusReason), s.Priority,
				l.time(s.CreatedAt), l.maybe(s.PlannedPickupAt), l.maybe(s.PickedUpAt), l.maybe(s.EstimatedDelivery),
				l.maybe(s.ActualDelivery), s.OriginCity, spreadsheet.Text(s.OriginAddress), s.DestinationCity,
				spreadsheet.Text(s.DestinationAddress),
				spreadsheet.Text(s.CustomerName), spreadsheet.Text(s.CustomerPhone),
				spreadsheet.Text(s.ConsigneeName), spreadsheet.Text(s.ConsigneePhone),
				spreadsheet.Text(s.CargoDescription),
				spreadsheet.Text(shipments.PiecesText(s.CargoPieces, s.CargoUnit)),
				spreadsheet.Number(s.CargoWeightKg), money.Text(s.CargoValueSantim),
				spreadsheet.Text(s.SpecialInstructions), spreadsheet.Text(s.DriverName), s.VehiclePlate,
				l.maybe(s.CustomerConfirmedAt), spreadsheet.Text(s.CustomerFeedback), l.maybe(s.AnonymisedAt),
			}
		}),
	}
}

func (l local) events(all []store.ExportEventsRow) table {
	return table{
		name: "events.csv",
		columns: []string{
			"Tracking number", "Time", "Event", "From status", "To status", "Reason", "Note", "By", "Source",
			"Latitude", "Longitude",
		},
		rows: each(all, func(e store.ExportEventsRow) []string {
			return []string{
				e.TrackingNumber, l.time(e.OccurredAt), strings.ReplaceAll(e.EventType, "_", " "),
				label(text.KindStatus, e.FromStatus), label(text.KindStatus, e.ToStatus),
				label(text.KindReason, e.Reason),
				spreadsheet.Text(e.Note), spreadsheet.Text(e.ActorName), e.Source, degrees(e.Latitude),
				degrees(e.Longitude),
			}
		}),
	}
}

// deliveries are the table of them, and their pictures: each delivery's are in a folder for
// its load, numbered from the second that a load has.
func (l local) deliveries(all []store.ExportDeliveriesRow) (table, []stored) {
	var files []stored
	before := map[string]int{}
	rows := each(all, func(d store.ExportDeliveriesRow) []string {
		before[d.TrackingNumber]++
		at := "deliveries/" + slug(d.TrackingNumber) + "/"
		if n := before[d.TrackingNumber]; n > 1 {
			at += strconv.Itoa(n) + "-"
		}
		pictures := picturesOf(d, at)
		files = append(files, pictures...)
		names := make([]string, len(pictures))
		for i, p := range pictures {
			names[i] = p.name
		}
		var latitude, longitude, near string
		if d.Latitude != 0 || d.Longitude != 0 {
			latitude, longitude = degrees(&d.Latitude), degrees(&d.Longitude)
		}
		if d.LocationVerified != nil {
			near = yesNo(*d.LocationVerified)
		}
		return []string{
			d.TrackingNumber, d.Status, l.time(d.RecordedAt), l.maybe(d.SyncedAt), spreadsheet.Text(d.RecipientName),
			spreadsheet.Text(d.RecipientPhone), spreadsheet.Text(d.DriverName), latitude, longitude, near,
			spreadsheet.Number(d.MismatchMeters), label(text.KindReason, d.LocationReason),
			spreadsheet.Text(d.DeliveryNotes),
			strings.Join(names, " "),
		}
	})
	return table{
		name: "deliveries.csv",
		columns: []string{
			"Tracking number", "Status", "Delivered", "Received by the office", "Recipient", "Recipient phone",
			"Driver",
			"Latitude", "Longitude", "At the drop-off", "Metres from the drop-off", "Reason away from the drop-off",
			"Notes", "Files",
		},
		rows: rows,
	}, files
}

// picturesOf are a delivery's signature and photos, whose names begin with at.
func picturesOf(d store.ExportDeliveriesRow, at string) []stored {
	var out []stored
	if d.SignatureKey != "" {
		out = append(out, stored{key: d.SignatureKey, name: at + "signature" + path.Ext(d.SignatureKey)})
	}
	for i, key := range d.PhotoKeys {
		out = append(out, stored{key: key, name: fmt.Sprintf("%sphoto-%d%s", at, i+1, path.Ext(key))})
	}
	return out
}

func (l local) people(all []store.ExportPeopleRow) table {
	return table{
		name: "people.csv",
		columns: []string{
			"Name", "Role", "Phone", "Email", "Active", "Vehicle", "Licence valid to", "Added", "Last sign-in",
			"Details removed",
		},
		rows: each(all, func(p store.ExportPeopleRow) []string {
			return []string{
				spreadsheet.Text(p.FullName), label(text.KindRole, p.Role), p.Phone, spreadsheet.Text(p.Email),
				yesNo(p.IsActive),
				p.VehiclePlate, day(p.LicenceExpiresOn), l.time(p.CreatedAt), l.maybe(p.LastLoginAt),
				l.maybe(p.AnonymisedAt),
			}
		}),
	}
}

func (l local) vehicles(all []store.ExportVehiclesRow) table {
	return table{
		name:    "vehicles.csv",
		columns: []string{"Plate", "Type", "Capacity (kg)", "Active", "Insurance valid to", "Inspection due", "Added"},
		rows: each(all, func(v store.ExportVehiclesRow) []string {
			return []string{
				v.PlateNumber, label(text.KindVehicleType, v.VehicleType), spreadsheet.Number(v.CapacityKg),
				yesNo(v.IsActive),
				day(v.InsuranceExpiresOn), day(v.InspectionDueOn), l.time(v.CreatedAt),
			}
		}),
	}
}

// documents are the table of them, and their files: each in a folder for its load, numbered so
// that two of one name don't collide.
func (l local) documents(all []store.ExportDocumentsRow) (table, []stored) {
	var files []stored
	rows := each(all, func(d store.ExportDocumentsRow) []string {
		title := strings.TrimSuffix(d.Name, path.Ext(d.Name))
		file := stored{key: d.StorageKey, name: fmt.Sprintf("documents/%s/%d-%s%s",
			slug(d.TrackingNumber), len(files)+1, slug(title), path.Ext(d.StorageKey))}
		files = append(files, file)
		return []string{
			d.TrackingNumber, label(text.KindDocument, d.Kind), spreadsheet.Text(d.Name),
			strconv.Itoa(int(d.SizeBytes)),
			spreadsheet.Text(d.UploadedByName), l.time(d.CreatedAt), file.name,
		}
	})
	return table{
		name:    "documents.csv",
		columns: []string{"Tracking number", "Kind", "Name", "Size (bytes)", "Added by", "Added", "File"},
		rows:    rows,
	}, files
}

func (l local) charges(all []store.ExportChargesRow) table {
	return table{
		name:    "charges.csv",
		columns: []string{"Tracking number", "Item", "Amount (ETB)", "Added"},
		rows: each(all, func(c store.ExportChargesRow) []string {
			return []string{
				c.TrackingNumber, spreadsheet.Text(c.Description), money.Text(c.AmountSantim), l.time(c.CreatedAt),
			}
		}),
	}
}

// each is a row for each of what a table lists.
func each[T any](all []T, row func(T) []string) [][]string {
	out := make([][]string, len(all))
	for i, one := range all {
		out[i] = row(one)
	}
	return out
}

// label is what the office calls a code, or empty for none.
func label(kind, code string) string {
	if code == "" {
		return ""
	}
	return text.Label(text.English, text.Office, kind, code)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// degrees are a latitude or a longitude, to a tenth of a metre.
func degrees(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', 6, 64)
}

func day(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format(time.DateOnly)
}
