package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"

	"github.com/kiflet/backend/internal/modules/identity/domain"
)

// tokenBytes is how much chance a token has in it.
const tokenBytes = 32

// newToken is a token that nobody can guess: a session's, a link's.
func newToken() string {
	b := make([]byte, tokenBytes)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken is how a token is kept: whoever reads the table can't use it.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// drawn are n characters of an alphabet, each as likely as another.
func drawn(alphabet string, n int) string {
	// A byte past the last whole run of the alphabet would favour its start.
	usable := 256 - 256%len(alphabet)
	out := make([]byte, 0, n)
	for b := make([]byte, n); len(out) < n; {
		rand.Read(b)
		for _, c := range b {
			if int(c) < usable && len(out) < n {
				out = append(out, alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return string(out)
}

const (
	digits = "0123456789"
	// readable has nothing that is easily misread for another.
	readable = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"

	codeDigits              = 6
	temporaryPINDigits      = 6
	temporaryPasswordLength = 10
)

// TemporaryPIN is a PIN to sign in with once. Like one that a driver chooses,
// it isn't 111111.
func TemporaryPIN() string {
	for {
		if pin := drawn(digits, temporaryPINDigits); domain.CheckPIN(pin) == nil {
			return pin
		}
	}
}

// TemporaryPassword is a password to sign in with once.
func TemporaryPassword() string { return drawn(readable, temporaryPasswordLength) }
