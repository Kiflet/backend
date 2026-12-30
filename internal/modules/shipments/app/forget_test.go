package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// TestForget: what loads say of people goes, and the files of their documents are for the
// caller to remove. Whatever fails is said, so that the whole of it is undone.
func TestForget(t *testing.T) {
	loads := []uuid.UUID{uuid.New(), uuid.New()}
	p := databasetest.New()
	p.Finds["RemoveDocuments"] = []any{"a/x.pdf", "a/y.pdf"}
	files, err := Service{}.Forget(t.Context(), p, loads)
	if err != nil || !slices.Equal(files, []string{"a/x.pdf", "a/y.pdf"}) {
		t.Errorf("%v, %v", files, err)
	}
	steps := []string{"RemoveDocuments", "ForgetWhatWasWritten", "ForgetCustomers"}
	if !slices.Equal(p.Ran, steps) {
		t.Errorf("ran %v", p.Ran)
	}
	for _, step := range steps {
		if got := databasetest.Last[[]uuid.UUID](t, p, step); !slices.Equal(got, loads) {
			t.Errorf("%s was of %v", step, got)
		}
		p.Fails = map[string]error{step: errLost}
		if files, err := (Service{}).Forget(t.Context(), p, loads); !errors.Is(err, errLost) || files != nil {
			t.Errorf("when %s fails: %v, %v", step, files, err)
		}
	}
}

func TestToForget(t *testing.T) {
	p, load := databasetest.New(), uuid.New()
	p.Finds["ListLoadsToForget"] = []any{load}
	got, err := Service{}.ToForget(t.Context(), p, now, 500)
	if err != nil || !slices.Equal(got, []uuid.UUID{load}) {
		t.Errorf("%v, %v", got, err)
	}
	want := store.ListLoadsToForgetParams{Before: now, MaxRows: 500}
	if asked := databasetest.Last[store.ListLoadsToForgetParams](t, p, "ListLoadsToForget"); asked != want {
		t.Errorf("asked for %+v", asked)
	}
	p.Fails["ListLoadsToForget"] = errLost
	if _, err := (Service{}).ToForget(t.Context(), p, now, 500); !errors.Is(err, errLost) {
		t.Errorf("without a database: %v", err)
	}
}

func TestDocumentsOfACompany(t *testing.T) {
	p, company := databasetest.New(), uuid.New()
	p.Finds["ListTenantDocumentKeys"] = []any{"a/x.pdf"}
	got, err := Service{}.Documents(t.Context(), p, company)
	if err != nil || !slices.Equal(got, []string{"a/x.pdf"}) {
		t.Errorf("%v, %v", got, err)
	}
	if asked := databasetest.Last[uuid.UUID](t, p, "ListTenantDocumentKeys"); asked != company {
		t.Errorf("asked for %v's", asked)
	}
	p.Fails["ListTenantDocumentKeys"] = errLost
	if _, err := (Service{}).Documents(t.Context(), p, company); !errors.Is(err, errLost) {
		t.Errorf("without a database: %v", err)
	}
}

func TestRename(t *testing.T) {
	p, company, who := databasetest.New(), uuid.New(), uuid.New()
	if err := (Service{}).Rename(t.Context(), p, company, who, "Former driver"); err != nil {
		t.Fatal(err)
	}
	got := databasetest.Last[store.RenameActorParams](t, p, "RenameActor")
	if got.Name != "Former driver" || *got.ActorID != who || got.TenantID != company {
		t.Errorf("renamed %+v", got)
	}
	p.Fails["RenameActor"] = errLost
	if err := (Service{}).Rename(t.Context(), p, company, who, "Former driver"); !errors.Is(err, errLost) {
		t.Errorf("without a database: %v", err)
	}
}
