package domain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
)

// Profile is who a driver's app is signed in as. Its digest is of its JSON, so a field
// that is added, renamed or moved here has every phone sent its profile once more.
type Profile struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Phone         string `json:"phone"`
	Company       string `json:"company"`
	Vehicle       string `json:"vehicle"` // the plate of their usual one, or empty
	MustChangePIN bool   `json:"must_change_pin"`
	// SMSNumber is where a driver without data texts what they did.
	SMSNumber string `json:"sms_number"`
	// OfficePhone is the company's number, for the driver to call.
	OfficePhone string   `json:"office_phone"`
	Settings    Settings `json:"settings"`
}

// Settings are the driver app's settings, kept here so that they follow the driver to a
// new phone (FR-026 AC-026.6).
type Settings struct {
	// Language is "en" or "am", or empty until the driver chooses one.
	Language     string `json:"language"`
	BatterySaver bool   `json:"battery_saver"`
	Vibrate      bool   `json:"vibrate"`
}

// Digest is what a cursor keeps of the profile.
func (p Profile) Digest() (uint64, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return 0, fmt.Errorf("a driver's profile: %w", err)
	}
	sum := sha256.Sum256(b)
	return binary.BigEndian.Uint64(sum[:8]), nil
}
