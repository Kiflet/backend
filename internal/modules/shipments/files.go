package shipments

import (
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// A document kept with a shipment, and a line of what its customer is
// charged.
type (
	Document = store.ShipmentDocument
	Charge   = store.ShipmentCharge
)

// NewDocument is a document whose file is stored (under StorageKey), to
// record with its shipment.
type NewDocument struct {
	TenantID   uuid.UUID
	ShipmentID uuid.UUID
	File       domain.File
	StorageKey string
	SizeBytes  int32
	// UploadedBy and UploadedByName are who added it.
	UploadedBy     uuid.UUID
	UploadedByName string
}

// The errors of a shipment's documents and charges.
var (
	ErrNoDocument = apperror.NotFound("Document not found.")
	ErrNoCharge   = apperror.NotFound("Charge not found.")
)
