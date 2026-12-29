package identity

import (
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
)

// User is a person as they are stored. Its driver profile columns (VehicleID,
// LicenceExpiresOn, the app settings) are the fleet module's. Account takes its
// place as each module that reads one is rewritten.
type User = store.User

// IsDriver reports whether u is a driver, and not of the office.
func IsDriver(u User) bool { return u.Role == domain.RoleDriver }

// Person is who someone is in their company.
type Person struct {
	Name string
	Role string
}

// IsDriver reports whether they are a driver, and not of the office.
func (p Person) IsDriver() bool { return p.Role == domain.RoleDriver }
