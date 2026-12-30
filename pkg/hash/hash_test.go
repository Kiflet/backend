package hash

import (
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestHashes(t *testing.T) {
	for name, tt := range map[string]struct {
		make   func(string) (string, error)
		check  func(secret, hash string) bool
		secret string
		cost   int
	}{
		"a password":        {Password, CheckPassword, "correct horse", passwordCost},
		"an empty password": {Password, CheckPassword, "", passwordCost},
		"a PIN":             {PIN, CheckPIN, "4821", pinCost},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first, err := tt.make(tt.secret)
			if err != nil {
				t.Fatal(err)
			}
			if cost, err := bcrypt.Cost([]byte(first)); err != nil || cost != tt.cost {
				t.Errorf("costs %d, %v; want %d", cost, err, tt.cost)
			}
			second, err := tt.make(tt.secret)
			if err != nil || second == first {
				t.Errorf("made twice, it is the same: %q, %v", second, err)
			}
			if !tt.check(tt.secret, first) || !tt.check(tt.secret, second) {
				t.Error("it isn't recognised")
			}
			if tt.check(tt.secret+"x", first) || tt.check(tt.secret, "not a hash") {
				t.Error("another passes for it")
			}
		})
	}
}

// TestTooLong: bcrypt reads 72 bytes, and refuses more rather than pass over the rest.
func TestTooLong(t *testing.T) {
	if _, err := Password(strings.Repeat("a", 73)); err == nil {
		t.Error("a password of 73 bytes was taken")
	}
}
