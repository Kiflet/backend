package domain

import (
	"time"
	"unicode/utf8"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Wrong passwords or PINs in a row lock an account for a while.
const (
	MaxFailedSignIns = 5
	LockedFor        = 15 * time.Minute
)

// How long a password may be: bcrypt ignores what comes after 72 bytes.
const (
	minPasswordLetters = 8
	maxPasswordBytes   = 72
)

// How long a PIN may be.
const (
	minPINDigits = 4
	maxPINDigits = 6
)

var (
	errShortPassword = apperror.Invalid("new_password", "Use at least 8 characters.")
	errLongPassword  = apperror.Invalid("new_password", "Use at most 72 characters.")
	errWeakPIN       = apperror.Invalid("new_pin",
		"Choose a PIN of 4 to 6 digits that isn't a simple sequence like 1234 or 1111.")
)

// CheckPassword says what is wrong with a password someone chose.
func CheckPassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordLetters {
		return errShortPassword
	}
	if len(password) > maxPasswordBytes {
		return errLongPassword
	}
	return nil
}

// CheckPIN refuses a PIN that isn't 4 to 6 digits, or that anyone would
// guess: one digit over and over, or digits in a row.
func CheckPIN(pin string) error {
	if len(pin) < minPINDigits || len(pin) > maxPINDigits {
		return errWeakPIN
	}
	same, up, down := true, true, true
	for i := range len(pin) {
		if pin[i] < '0' || pin[i] > '9' {
			return errWeakPIN
		}
		if i == 0 {
			continue
		}
		same = same && pin[i] == pin[i-1]
		up = up && pin[i] == pin[i-1]+1
		down = down && pin[i] == pin[i-1]-1
	}
	if same || up || down {
		return errWeakPIN
	}
	return nil
}
