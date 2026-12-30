package app

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

func TestDelete(t *testing.T) {
	p, company, broken := databasetest.New(), uuid.New(), errors.New("the connection was lost")
	if err := (&Companies{}).Delete(t.Context(), p, company); err != nil {
		t.Fatal(err)
	}
	if got := databasetest.Last[uuid.UUID](t, p, "DeleteTenant"); got != company {
		t.Errorf("deleted %v", got)
	}
	p.Fails["DeleteTenant"] = broken
	if err := (&Companies{}).Delete(t.Context(), p, company); !errors.Is(err, broken) {
		t.Errorf("without a database: %v", err)
	}
}
