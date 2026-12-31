package server

import (
	"context"
	_ "embed" // the document
	"net/http"

	"github.com/kiflet/backend/internal/platform/api"
)

// specification is api/openapi/v1.yaml's public part, which make api writes.
//
//go:embed static/openapi.json
var specification []byte

// Specification implements the one operation that is no module's: the description of the
// public API.
type Specification struct{}

// GetPublicSpecification serves it.
func (*Specification) GetPublicSpecification(
	context.Context, api.GetPublicSpecificationRequestObject,
) (api.GetPublicSpecificationResponseObject, error) {
	return document(specification), nil
}

// document is JSON that is written already.
type document []byte

// VisitGetPublicSpecificationResponse answers with it. It changes only with a release.
func (d document) VisitGetPublicSpecificationResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, err := w.Write(d)
	return err
}
