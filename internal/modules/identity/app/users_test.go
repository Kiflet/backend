package app

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// TestForget: someone who isn't there to forget, or is still at work, is nobody.
func TestForget(t *testing.T) {
	p, company, who := databasetest.New(), uuid.New(), uuid.New()
	if err := (Users{}).Forget(t.Context(), p, company, who, "Former driver"); err != nil {
		t.Fatal(err)
	}
	want := store.ForgetUserParams{FullName: "Former driver", ID: who, TenantID: company}
	if got := databasetest.Last[store.ForgetUserParams](t, p, "ForgetUser"); got != want {
		t.Errorf("forgot %+v", got)
	}
	p.Changes["ForgetUser"] = 0
	if err := (Users{}).Forget(t.Context(), p, company, who, "Former driver"); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("nobody: %v", err)
	}
	p.Fails["ForgetUser"] = errLost
	if err := (Users{}).Forget(t.Context(), p, company, who, "Former driver"); !errors.Is(err, errLost) {
		t.Errorf("without a database: %v", err)
	}
}
