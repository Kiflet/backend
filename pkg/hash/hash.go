// Package hash turns what people sign in with into what may be stored of it. Bcrypt is slow on
// purpose, so that whoever takes the database can't try many.
package hash

import "golang.org/x/crypto/bcrypt"

// Each more doubles the time. A driver's PIN is checked on every phone's sign-in and has a
// limit on tries, and four digits are found whatever the cost, so it takes less.
const (
	passwordCost = 12
	pinCost      = 10
)

// Password is what is stored of a password.
func Password(password string) (string, error) { return of(password, passwordCost) }

// PIN is what is stored of a driver's PIN.
func PIN(pin string) (string, error) { return of(pin, pinCost) }

// CheckPassword says whether password is the one that hash was made of.
func CheckPassword(password, hash string) bool { return matches(password, hash) }

// CheckPIN says whether pin is the one that hash was made of.
func CheckPIN(pin, hash string) bool { return matches(pin, hash) }

func of(secret string, cost int) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(secret), cost)
	return string(b), err
}

func matches(secret, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(secret)) == nil
}
