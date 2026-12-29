// Package audit is the audit module (docs/architecture.md, section 4): the
// append-only record of security-relevant actions, such as sign-ins, account
// and credential changes and settings. What happens to a shipment is in its
// own timeline instead (shipment_events).
//
// It owns audit_logs, which a trigger keeps append-only. Its use cases are in
// app; whoever calls one declares the interface it needs.
package audit

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit/domain"
	"github.com/kiflet/backend/internal/modules/identity"
)

// Action is the code of something that was done.
type Action = domain.Action

// What an action is done to, when the log names it to people.
const (
	OnPerson  = "user"
	OnCompany = "tenant"
)

// Entry is an action to record. OldValue and NewValue are kept as JSON; nil
// records nothing.
type Entry struct {
	TenantID   uuid.UUID
	UserID     uuid.UUID
	Action     Action
	EntityType string
	EntityID   uuid.UUID
	OldValue   any
	NewValue   any
	IP         string
	UserAgent  string
}

// By is the entry of something that a did.
func (e Entry) By(a identity.Actor) Entry {
	e.TenantID, e.UserID, e.IP, e.UserAgent = a.TenantID, a.UserID, a.IP, a.UserAgent
	return e
}

// Record is an action recorded.
type Record struct {
	ID         uuid.UUID
	TenantID   uuid.UUID
	UserID     uuid.UUID
	Action     Action
	EntityType string
	EntityID   uuid.UUID
	OldValue   json.RawMessage
	NewValue   json.RawMessage
	IP         string
	UserAgent  string
	At         time.Time
}

// Place is a place in a log: just after, so older than, the action recorded
// at At with this ID. The zero Place is the newest.
type Place struct {
	At time.Time
	ID uuid.UUID
}

// Filter narrows the log of every company. Zero fields match all.
type Filter struct {
	// TenantID matches a company's own rows and the platform's actions on
	// it.
	TenantID     uuid.UUID
	Action       Action
	IP           string
	Since, Until time.Time
	// After starts from after a place in the log.
	After Place
}
