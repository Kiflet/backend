package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

func TestCancelOpen(t *testing.T) {
	p := databasetest.New()
	p.Finds["VoidOpenInvoices"] = []any{"INV-7", "INV-9"}
	got, err := (&Operator{}).CancelOpen(t.Context(), p, company)
	if err != nil || !slices.Equal(got, []string{"INV-7", "INV-9"}) {
		t.Errorf("%v, %v", got, err)
	}
	if of := databasetest.Last[*uuid.UUID](t, p, "VoidOpenInvoices"); *of != company {
		t.Errorf("cancelled %v's", *of)
	}
	p.Fails["VoidOpenInvoices"] = errDown
	if _, err := (&Operator{}).CancelOpen(t.Context(), p, company); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
}
