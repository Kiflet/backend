package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// TestForget: who received loads goes, and the files of the pictures are for the caller to
// remove. Whatever fails is said, so that the whole of it is undone.
func TestForget(t *testing.T) {
	loads := []uuid.UUID{uuid.New(), uuid.New()}
	p := databasetest.New()
	p.Finds["RemovePictures"] = []any{"a/signature.png", "a/one.jpg"}
	files, err := (&Proofs{}).Forget(t.Context(), p, loads)
	if err != nil || !slices.Equal(files, []string{"a/signature.png", "a/one.jpg"}) {
		t.Errorf("%v, %v", files, err)
	}
	for _, step := range []string{"RemovePictures", "ForgetReceivers"} {
		if got := databasetest.Last[[]uuid.UUID](t, p, step); !slices.Equal(got, loads) {
			t.Errorf("%s was of %v", step, got)
		}
		p.Fails = map[string]error{step: errDown}
		if files, err := (&Proofs{}).Forget(t.Context(), p, loads); !errors.Is(err, errDown) || files != nil {
			t.Errorf("when %s fails: %v, %v", step, files, err)
		}
	}
}

func TestPicturesOfACompany(t *testing.T) {
	p, company := databasetest.New(), uuid.New()
	p.Finds["ListTenantPictureKeys"] = []any{"a/one.jpg"}
	got, err := (&Proofs{}).Pictures(t.Context(), p, company)
	if err != nil || !slices.Equal(got, []string{"a/one.jpg"}) {
		t.Errorf("%v, %v", got, err)
	}
	if asked := databasetest.Last[uuid.UUID](t, p, "ListTenantPictureKeys"); asked != company {
		t.Errorf("asked for %v's", asked)
	}
	p.Fails["ListTenantPictureKeys"] = errDown
	if _, err := (&Proofs{}).Pictures(t.Context(), p, company); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}
