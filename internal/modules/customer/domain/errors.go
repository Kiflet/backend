// Package domain is the customer module's rules: how much of a load its tracking
// page shows, in which words, and what the receiver of a delivery may answer.
package domain

import (
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// What a customer is told went wrong, in the language of their page by its Key.
var (
	ErrNumberUnknown = problem(apperror.KindNotFound, "", "error.number_unknown")
	ErrLinkGone      = problem(apperror.KindNotFound, "", "error.link_gone")
	ErrPhone         = problem(apperror.KindInvalid, "phone", "error.phone")
	ErrNoteRequired  = problem(apperror.KindInvalid, "note", "error.feedback_required")
	ErrNoPicture     = problem(apperror.KindNotFound, "", "error.not_found")
	ErrPassExpired   = problem(apperror.KindUnauthorized, "", "error.lookup_expired")
)

func problem(kind apperror.Kind, field, key string) error {
	return &apperror.Error{Kind: kind, Field: field, Key: key, Message: text.T(text.English, key)}
}
