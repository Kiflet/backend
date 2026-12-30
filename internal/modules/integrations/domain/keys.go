// Package domain is the integrations module's rules: what a key of the public API is,
// what a webhook may be told of and where, what it is sent and how that is signed, and
// when a message that wasn't taken goes again.
package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// MostKeys is how many working keys a company may hold.
const MostKeys = 10

const (
	// keyStart begins every key, so that one pasted in the wrong place is seen for what
	// it is.
	keyStart = "kf_"
	// keyBytes are drawn at random for a key.
	keyBytes = 25
	// shownOfKey is how much of what follows keyStart is kept, to tell keys apart by.
	shownOfKey = 6
	// shortestKey is less than any key ever made.
	shortestKey = 20
	// longestKeyName is in characters.
	longestKeyName = 60
)

// The errors of keys.
var (
	ErrBadKey = &apperror.Error{
		Kind:    apperror.KindUnauthorized,
		Message: "That API key isn't valid. Send a working key as: Authorization: Bearer kf_…",
	}
	ErrNoKey       = apperror.NotFound("That key doesn't exist or is already revoked.")
	ErrTooManyKeys = apperror.Limit("A company can hold 10 working keys. Revoke one that is no longer used.")
)

// Key is a key of the public API. The key itself isn't kept: only its hash, and how it
// begins.
type Key struct {
	ID         uuid.UUID
	Name       string
	Prefix     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	// RevokedAt is nil for a key that works.
	RevokedAt *time.Time
}

// NewKey is a key nobody has: this is the one time it can be read.
func NewKey() string {
	drawn := make([]byte, keyBytes)
	rand.Read(drawn)
	return keyStart + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn))
}

// PrefixOf is how a key begins, to show it by.
func PrefixOf(key string) string { return key[:len(keyStart)+shownOfKey] }

// HashOf is what is kept of a key, to know it by. It has 200 random bits, so a hash
// that is quick to work out can't be guessed back.
func HashOf(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// MayBeKey says whether something sent could be a key at all.
func MayBeKey(sent string) bool { return strings.HasPrefix(sent, keyStart) && len(sent) >= shortestKey }

// KeyName is the name someone gives a key, as it is kept.
func KeyName(given string) (string, error) {
	name := strings.Join(strings.Fields(given), " ")
	if name == "" || utf8.RuneCountInString(name) > longestKeyName {
		return "", apperror.Invalid("name", "Name the key after what will use it, in up to 60 characters.")
	}
	return name, nil
}
