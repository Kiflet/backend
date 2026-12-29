package service

import (
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// The errors a person can act on are internal/platform/apperror's, shared
// with the modules.
type (
	Error = apperror.Error
	Kind  = apperror.Kind
)

const (
	KindInvalid      = apperror.KindInvalid
	KindNotFound     = apperror.KindNotFound
	KindConflict     = apperror.KindConflict
	KindForbidden    = apperror.KindForbidden
	KindUnauthorized = apperror.KindUnauthorized
	KindLimit        = apperror.KindLimit
	KindPrecondition = apperror.KindPrecondition
	KindTooLarge     = apperror.KindTooLarge
	KindUpgrade      = apperror.KindUpgrade
)

var (
	invalid      = apperror.Invalid
	notFound     = apperror.NotFound
	conflict     = apperror.Conflict
	forbidden    = apperror.Forbidden
	limitReached = apperror.Limit
	// AsError extracts a domain error, if err is one.
	AsError = apperror.As
	// IsNotFound reports whether err is a not-found domain error.
	IsNotFound = apperror.IsNotFound
)

var (
	ErrNotDriver    = &Error{Kind: KindForbidden, Message: "Only drivers can use the driver app."}
	ErrUnauthorized = identity.ErrNotAllowed
)

// suspended is the error for a suspended company's users: they can't sign in
// to ask on the Help page, so it says where to write.
func (c *core) suspended() error { return identity.Suspended(c.cfg.SupportEmail) }

// errNotYours is a driver's item about a load that never was theirs.
var errNotYours = &Error{
	Kind: KindForbidden, Code: driversync.RefusedNotFound, Message: "This shipment is not assigned to you.",
}
