package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/pkg/storage"
)

// cabinet is where a load's papers are kept: Postgres, with the rows that each
// query finds, the storage, and the modules asked.
type cabinet struct {
	pgx.Tx
	shelf
	stored    map[string]string // the files, by their keys
	audited   []audit.Entry
	committed bool
	log       bytes.Buffer
}

type counted struct{ N int64 }

// filled is a cabinet with one load, which has a document and a charge.
func filled() *cabinet {
	const key = "documents/a/b/c.pdf"
	return &cabinet{
		stored: map[string]string{key: "%PDF"},
		shelf: shelf{fails: map[string]error{}, finds: map[string][]any{
			"GetShipmentByID": {store.Shipment{}},
			"ListShipmentDocuments": {
				store.ShipmentDocument{Name: "Waybill 12.pdf", Kind: "waybill", ContentType: "application/pdf", SizeBytes: 4, StorageKey: key, UploadedByName: "Almaz", CreatedAt: now},
			},
			"GetShipmentDocument":    {store.ShipmentDocument{Name: "Waybill 12.pdf", StorageKey: key}},
			"CountShipmentDocuments": {counted{domain.MaxDocumentsPerLoad - 1}},
			"CreateShipmentDocument": {store.ShipmentDocument{Name: "Customs papers.pdf"}},
			"DeleteShipmentDocument": {struct{ Key string }{key}},
			"ListShipmentCharges": {
				store.ShipmentCharge{Description: "Freight", AmountSantim: 900_000, CreatedAt: now},
				store.ShipmentCharge{Description: "Discount", AmountSantim: -50_000},
			},
			"CountShipmentCharges": {counted{domain.MaxChargesPerShipment - 1}},
			"CreateShipmentCharge": {store.ShipmentCharge{}},
			"DeleteShipmentCharge": {struct{}{}},
		}},
	}
}

func (c *cabinet) papers() *Papers {
	return NewPapers(PapersDeps{
		DB: c, Loads: New(events.Bus(nil)), Standing: c, Files: c, Audit: c, Log: slog.New(slog.NewTextHandler(&c.log, nil)),
	})
}

func (c *cabinet) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return c.shelf.Exec(ctx, sql, args...)
}
func (c *cabinet) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return c.shelf.Query(ctx, sql, args...)
}
func (c *cabinet) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if name := queryName(sql); len(c.finds[name]) == 0 {
		return row{err: errors.Join(c.asked(name, args), pgx.ErrNoRows)}
	}
	return c.shelf.QueryRow(ctx, sql, args...)
}
func (c *cabinet) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	return database.Run(ctx, c, fn)
}
func (c *cabinet) Commit(context.Context) error {
	c.committed = c.fails["Commit"] == nil
	return c.fails["Commit"]
}
func (c *cabinet) Rollback(context.Context) error { return nil }

func (c *cabinet) RequireWritable(context.Context, database.Conn, uuid.UUID) error {
	return c.fails["RequireWritable"]
}
func (c *cabinet) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	c.audited = append(c.audited, e)
}

func (c *cabinet) Upload(_ context.Context, key string, content io.Reader, contentType string) (string, error) {
	file, err := io.ReadAll(content)
	if contentType != "application/pdf" {
		err = errors.New("not what it is")
	}
	c.stored[key] = string(file)
	return key, errors.Join(err, c.fails["Upload"])
}
func (c *cabinet) Download(_ context.Context, key string) (io.ReadCloser, error) {
	file, ok := c.stored[key]
	if !ok {
		return nil, storage.ErrFileNotFound
	}
	return io.NopCloser(strings.NewReader(file)), c.fails["Download"]
}
func (c *cabinet) Delete(_ context.Context, key string) error {
	delete(c.stored, key)
	return c.fails["Delete"]
}

func clerk() identity.Actor {
	return identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz"}
}

func TestDocuments(t *testing.T) {
	c, by, load := filled(), clerk(), uuid.New()
	kept, err := c.papers().Documents(t.Context(), by.TenantID, load)
	want := Document{
		Name: "Waybill 12.pdf", Kind: "waybill", ContentType: "application/pdf", SizeBytes: 4,
		AddedBy: "Almaz", AddedAt: now, key: "documents/a/b/c.pdf",
	}
	if err != nil || !slices.Equal(kept, []Document{want}) {
		t.Errorf("listed %+v, %v", kept, err)
	}
	document, file, err := c.papers().OpenDocument(t.Context(), by.TenantID, load, uuid.New())
	if err != nil || document.Name != "Waybill 12.pdf" {
		t.Fatalf("opened %+v, %v", document, err)
	}
	if content, err := io.ReadAll(file); err != nil || string(content) != "%PDF" {
		t.Errorf("read %q, %v", content, err)
	}

	delete(c.stored, "documents/a/b/c.pdf")
	if _, _, err := c.papers().OpenDocument(t.Context(), by.TenantID, load, uuid.New()); refusal(t, err).Message != "File not found." {
		t.Errorf("without its file: %v", err)
	}
	c.finds["GetShipmentDocument"] = nil
	if _, _, err := c.papers().OpenDocument(t.Context(), by.TenantID, load, uuid.New()); !errors.Is(err, errNoDocument) {
		t.Errorf("no such document: %v", err)
	}
}

func TestAddDocument(t *testing.T) {
	c, by, load := filled(), clerk(), uuid.New()
	pdf := []byte("%PDF-1.7\n")
	added, err := c.papers().AddDocument(t.Context(), by, Upload{Load: load, Kind: "customs", Content: pdf})
	if err != nil || added.Name != "Customs papers.pdf" || !c.committed {
		t.Fatalf("added %+v, %v", added, err)
	}
	gave := c.gave["CreateShipmentDocument"][0]
	key, _ := gave[4].(string)
	under := "documents/" + by.TenantID.String() + "/" + load.String() + "/"
	if !strings.HasPrefix(key, under) || !strings.HasSuffix(key, ".pdf") || len(key) < len(under)+20 || c.stored[key] != string(pdf) {
		t.Errorf("stored as %q, of %v", key, c.stored)
	}
	if want := []any{by.TenantID, load, "customs", "Customs papers.pdf", key, "application/pdf", int32(9), &by.UserID, "Almaz"}; !reflect.DeepEqual(gave, want) {
		t.Errorf("recorded %v, want %v", gave, want)
	}
	entry := audit.Entry{
		Action: "document_added", EntityType: "shipment", EntityID: load,
		NewValue: map[string]any{"document": "Customs papers.pdf", "kind": "customs", "bytes": 9},
	}.By(by)
	if !reflect.DeepEqual(c.audited, []audit.Entry{entry}) {
		t.Errorf("the log has %+v", c.audited)
	}
}

// TestAddDocumentRefused: what is refused, or fails, leaves no file behind.
func TestAddDocumentRefused(t *testing.T) {
	pdf := []byte("%PDF-1.7\n")
	for name, tc := range map[string]struct {
		kind    string
		spoil   func(*cabinet)
		message string // of a refusal
		uploads bool
	}{
		"of no kind":        {"receipt", func(*cabinet) {}, "Choose what the document is.", false},
		"another company's": {"other", func(c *cabinet) { c.finds["GetShipmentByID"] = nil }, "Shipment not found.", false},
		"forgotten": {"other", func(c *cabinet) {
			c.finds["GetShipmentByID"] = []any{store.Shipment{AnonymisedAt: &now}}
		}, "This shipment's details were removed at the end of the keeping period, so it takes no new documents.", false},
		"one too many": {"other", func(c *cabinet) {
			c.finds["CountShipmentDocuments"] = []any{counted{domain.MaxDocumentsPerLoad}}
		}, domain.ErrTooManyDocuments.Error(), false},
		"unpaid":       {"other", func(c *cabinet) { c.fails["RequireWritable"] = unpaid }, unpaid.Error(), true},
		"not counted":  {"other", func(c *cabinet) { c.fails["CountShipmentDocuments"] = errDown }, "", false},
		"not stored":   {"other", func(c *cabinet) { c.fails["Upload"] = errDown }, "", true},
		"not recorded": {"other", func(c *cabinet) { c.fails["CreateShipmentDocument"] = errDown }, "", true},
		"not kept":     {"other", func(c *cabinet) { c.fails["Commit"] = errDown }, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			c := filled()
			tc.spoil(c)
			_, err := c.papers().AddDocument(t.Context(), clerk(), Upload{Load: uuid.New(), Kind: tc.kind, Content: pdf})
			if tc.message == "" && !errors.Is(err, errDown) || tc.message != "" && refusal(t, err).Message != tc.message {
				t.Errorf("answered %v", err)
			}
			if c.committed {
				t.Error("kept it")
			}
			if name != "not stored" && len(c.stored) != 1 {
				t.Errorf("left %v", c.stored)
			}
		})
	}
}

func TestRemoveDocument(t *testing.T) {
	c, by, load, id := filled(), clerk(), uuid.New(), uuid.New()
	c.fails["Delete"] = errDown // the document is gone all the same
	if err := c.papers().RemoveDocument(t.Context(), by, load, id); err != nil || !c.committed || len(c.stored) != 0 {
		t.Errorf("removed: %v, and left %v", err, c.stored)
	}
	if !strings.Contains(c.log.String(), "could not be deleted") {
		t.Errorf("logged %q", c.log.String())
	}
	if want := []any{by.TenantID, load, id}; !reflect.DeepEqual(c.gave["DeleteShipmentDocument"][0], want) {
		t.Errorf("removed with %v", c.gave["DeleteShipmentDocument"])
	}
	entry := audit.Entry{
		Action: "document_removed", EntityType: "shipment", EntityID: load, OldValue: map[string]any{"document": id},
	}.By(by)
	if !reflect.DeepEqual(c.audited, []audit.Entry{entry}) {
		t.Errorf("the log has %+v", c.audited)
	}

	c = filled()
	c.finds["DeleteShipmentDocument"] = nil
	if err := c.papers().RemoveDocument(t.Context(), by, load, id); !errors.Is(err, errNoDocument) || len(c.stored) != 1 {
		t.Errorf("no such document: %v, and left %v", err, c.stored)
	}
	c = filled()
	c.fails["Commit"] = errDown
	if err := c.papers().RemoveDocument(t.Context(), by, load, id); !errors.Is(err, errDown) || len(c.stored) != 1 {
		t.Errorf("not kept: %v, and left %v", err, c.stored)
	}
}

func TestCharges(t *testing.T) {
	c, by, load, id := filled(), clerk(), uuid.New(), uuid.New()
	charges, total, err := c.papers().Charges(t.Context(), by.TenantID, load)
	if err != nil || total != 850_000 || len(charges) != 2 ||
		charges[0] != (Charge{Description: "Freight", Santim: 900_000, AddedAt: now}) {
		t.Errorf("charged %+v, %d in all, %v", charges, total, err)
	}
	if err := c.papers().AddCharge(t.Context(), by, load, " Loading ", -100); err != nil || !c.committed {
		t.Errorf("added: %v", err)
	}
	if want := []any{by.TenantID, load, "Loading", int64(-100), &by.UserID}; !reflect.DeepEqual(c.gave["CreateShipmentCharge"][0], want) {
		t.Errorf("added %v", c.gave["CreateShipmentCharge"])
	}
	if err := c.papers().RemoveCharge(t.Context(), by, load, id); err != nil {
		t.Errorf("removed: %v", err)
	}
	if want := []any{by.TenantID, load, id}; !reflect.DeepEqual(c.gave["DeleteShipmentCharge"][0], want) {
		t.Errorf("removed with %v", c.gave["DeleteShipmentCharge"])
	}
	entries := []audit.Entry{
		audit.Entry{
			Action: "charge_added", EntityType: "shipment", EntityID: load,
			NewValue: map[string]any{"description": "Loading", "amount_santim": int64(-100)},
		}.By(by),
		audit.Entry{
			Action: "charge_removed", EntityType: "shipment", EntityID: load, OldValue: map[string]any{"charge": id},
		}.By(by),
	}
	if !reflect.DeepEqual(c.audited, entries) {
		t.Errorf("the log has %+v", c.audited)
	}
}

func TestChargesRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(*cabinet)
		want  error
	}{
		"another company's": {func(c *cabinet) { c.finds["GetShipmentByID"] = nil }, shipments.ErrNoShipment},
		"unpaid":            {func(c *cabinet) { c.fails["RequireWritable"] = unpaid }, unpaid},
		"one too many": {func(c *cabinet) {
			c.finds["CountShipmentCharges"] = []any{counted{domain.MaxChargesPerShipment}}
		}, domain.ErrTooManyCharges},
		"not counted": {func(c *cabinet) { c.fails["CountShipmentCharges"] = errDown }, errDown},
		"not added":   {func(c *cabinet) { c.fails["CreateShipmentCharge"] = errDown }, errDown},
	} {
		c := filled()
		tc.spoil(c)
		if err := c.papers().AddCharge(t.Context(), clerk(), uuid.New(), "Freight", 100); !errors.Is(err, tc.want) || c.committed {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	c := filled()
	if err := c.papers().AddCharge(t.Context(), clerk(), uuid.New(), " ", 100); refusal(t, err).Field != "description" {
		t.Errorf("for nothing: %v", err)
	}
	c.finds["DeleteShipmentCharge"] = nil
	if err := c.papers().RemoveCharge(t.Context(), clerk(), uuid.New(), uuid.New()); refusal(t, err).Message != "Charge not found." {
		t.Errorf("no such charge: %v", err)
	}
}

// TestPapersFaults: what fails in the database is returned, not taken for none.
func TestPapersFaults(t *testing.T) {
	for query, ask := range map[string]func(context.Context, *Papers) error{
		"ListShipmentDocuments": func(ctx context.Context, p *Papers) error {
			_, err := p.Documents(ctx, uuid.New(), uuid.New())
			return err
		},
		"GetShipmentDocument": func(ctx context.Context, p *Papers) error {
			_, _, err := p.OpenDocument(ctx, uuid.New(), uuid.New(), uuid.New())
			return err
		},
		"Download": func(ctx context.Context, p *Papers) error {
			_, _, err := p.OpenDocument(ctx, uuid.New(), uuid.New(), uuid.New())
			return err
		},
		"DeleteShipmentDocument": func(ctx context.Context, p *Papers) error {
			return p.RemoveDocument(ctx, clerk(), uuid.New(), uuid.New())
		},
		"ListShipmentCharges": func(ctx context.Context, p *Papers) error {
			_, _, err := p.Charges(ctx, uuid.New(), uuid.New())
			return err
		},
		"DeleteShipmentCharge": func(ctx context.Context, p *Papers) error {
			return p.RemoveCharge(ctx, clerk(), uuid.New(), uuid.New())
		},
	} {
		c := filled()
		c.fails[query] = errDown
		if err := ask(t.Context(), c.papers()); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", query, err)
		}
	}
}
