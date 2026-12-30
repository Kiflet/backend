//go:build integration

package integration

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/pkg/storage"
)

// TestProofsOfAnotherCompany (FR-020): each of the queries behind the proofs of
// delivery, asked by one company about another's, finds and changes nothing. The
// connection is one that sees every company's rows, so that it is the query that
// keeps them apart, and not only the wall in the database.
func TestProofsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Proofs"), e.company("Asked Proofs")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, phone, pin := theirs.addDriver("Derartu Tulu")
	driver := uuid.MustParse(driverID)
	id, _ := theirs.book("Addis Ababa", "Adama", driverID)
	load, receiver := uuid.MustParse(id), "0911987654"
	exec(t, `UPDATE shipments SET consignee_name = 'The store', consignee_phone = $2 WHERE id = $1`, load, receiver)
	app := e.signIn(phone, pin)
	first, second := clientID(), clientID()
	if r := app.pod(api.SyncPOD{ClientId: first, ShipmentId: id, RecipientName: "Almaz Desta"}); !r.Ok {
		t.Fatalf("the delivery: %+v", r)
	}
	if r := app.pod(api.SyncPOD{ClientId: second, ShipmentId: id, RecipientName: "Hana Girma"}); r.Code != "held_for_review" {
		t.Fatalf("a second one: %+v", r)
	}
	byClient := func(clientID string) uuid.UUID {
		return scalar[uuid.UUID](t, `SELECT id FROM proof_of_deliveries WHERE client_id = $1`, clientID)
	}
	accepted, held := byClient(first), byClient(second)

	files, err := storage.NewLocalStorage(e.files)
	if err != nil {
		t.Fatal(err)
	}
	ctx, q := t.Context(), store.New(pool)
	proofs := proofapp.NewProofs(proofapp.ProofsDeps{DB: everyRow{pool}, Files: files, Now: time.Now})
	for company, want := range map[uuid.UUID]int{us: 0, them: 1} {
		found := func(what string, n int, err error) {
			t.Helper()
			if errors.Is(err, pgx.ErrNoRows) || apperror.IsNotFound(err) {
				err = nil
			}
			if err != nil || n != want {
				t.Errorf("%s, by %v: %d, %v; want %d", what, company, n, err, want)
			}
		}
		one := func(err error) int {
			if err != nil {
				return 0
			}
			return 1
		}
		_, err := q.GetProofByClientID(ctx, store.GetProofByClientIDParams{TenantID: company, DriverID: driver, ClientID: first})
		found("sent before", one(err), err)
		_, err = q.GetAcceptedDriver(ctx, store.GetAcceptedDriverParams{TenantID: company, ShipmentID: load})
		found("who proved it", one(err), err)
		_, err = q.GetHeldProof(ctx, store.GetHeldProofParams{TenantID: company, ShipmentID: load, ID: held})
		found("held", one(err), err)
		n, err := proofs.CountHeld(ctx, pool, company, load)
		found("how many are held", n, err)
		deliveries, err := proofs.Deliveries(ctx, company, load)
		found("all of them", len(deliveries)/2, err)
		signed, err := proofs.Recipients(ctx, pool, company, []string{receiver}, 5)
		found("who signed before", len(signed[receiver]), err)
		picture, err := proofs.Picture(ctx, company, load, accepted, 0)
		found("a signature", one(err), err)
		if err == nil {
			if err := picture.Content.Close(); err != nil {
				t.Error(err)
			}
		}
	}

	if err := q.ReviewProof(ctx, store.ReviewProofParams{TenantID: us, ID: held, Status: "dismissed"}); err != nil {
		t.Fatal(err)
	}
	if state := scalar[string](t, `SELECT status FROM proof_of_deliveries WHERE id = $1`, held); state != "held" {
		t.Errorf("we reviewed theirs: it is %s", state)
	}
	// Nor can one of ours be of their load, or a picture of ours be of their proof.
	_, err = q.CreateProof(ctx, store.CreateProofParams{
		TenantID: us, ShipmentID: load, DriverID: driver, RecipientName: "No one", PhotoUrls: []string{}, RecordedAt: time.Now(), Status: "held",
	})
	wantReference(t, "our proof of their load", err)
	wantReference(t, "our picture of their proof", q.AddPicture(ctx, store.AddPictureParams{
		TenantID: us, PodID: held, Kind: "photo", Position: 1, StorageKey: "a.jpg", ContentType: "image/jpeg",
	}))
}

// TestUploadsOfAnotherCompany (FR-021): nor do the queries behind the files that the
// drivers' apps upload find or change another company's, or another driver's.
func TestUploadsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Uploads"), e.company("Asked Uploads")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, phone, pin := theirs.addDriver("Derartu Tulu")
	colleague, _, _ := theirs.addDriver("Hana Girma")
	photo, _ := uploadFiles(t)
	ticket := e.signIn(phone, pin).prepare(describe("photo", photo))[0]

	files, err := storage.NewLocalStorage(e.files)
	if err != nil {
		t.Fatal(err)
	}
	ctx, q := t.Context(), store.New(pool)
	uploads := proofapp.NewUploads(proofapp.UploadsDeps{DB: everyRow{pool}, Files: files, Now: time.Now})
	for company, want := range map[uuid.UUID]error{us: pgx.ErrNoRows, them: nil} {
		if _, err := q.GetUpload(ctx, store.GetUploadParams{TenantID: company, ID: ticket.Id}); !errors.Is(err, want) {
			t.Errorf("by its ID, by %v: %v, want %v", company, err, want)
		}
		_, err := q.GetDriverUploadByKey(ctx, store.GetDriverUploadByKeyParams{TenantID: company, DriverID: uuid.MustParse(driverID), StorageKey: ticket.Key})
		if !errors.Is(err, want) {
			t.Errorf("by its key, by %v: %v, want %v", company, err, want)
		}
		if keys, err := new(proofapp.Proofs).Pictures(ctx, pool, company); err != nil || slices.Contains(keys, ticket.Key) != (want == nil) {
			t.Errorf("among all of %v's: %v, %v", company, keys, err)
		}
	}
	_, err = q.GetDriverUploadByKey(ctx, store.GetDriverUploadByKeyParams{TenantID: them, DriverID: uuid.MustParse(colleague), StorageKey: ticket.Key})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a colleague's, by its key: %v", err)
	}
	stored := func(company uuid.UUID) int64 {
		t.Helper()
		if err := q.MarkUploadStored(ctx, store.MarkUploadStoredParams{TenantID: company, ID: ticket.Id}); err != nil {
			t.Fatal(err)
		}
		return scalar[int64](t, `SELECT count(stored_at) FROM uploads WHERE id = $1`, ticket.Id)
	}
	if stored(us) != 0 || stored(them) != 1 {
		t.Error("theirs is stored once we say so, or isn't once they do")
	}
	_, err = q.PrepareUpload(ctx, store.PrepareUploadParams{
		TenantID: us, DriverID: uuid.MustParse(driverID), Kind: "photo", StorageKey: ours.tenant() + "/uploads/a.jpg", ContentType: "image/jpeg", SizeBytes: 1,
		Md5: "0123456789abcdef0123456789abcdef",
	})
	wantReference(t, "our upload by their driver", err)
}
