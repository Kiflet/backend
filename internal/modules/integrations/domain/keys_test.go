package domain

import (
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	key := NewKey()
	if len(key) != 43 || !strings.HasPrefix(key, "kf_") || strings.ToLower(key) != key || !MayBeKey(key) {
		t.Errorf("a key: %q", key)
	}
	if key == NewKey() {
		t.Error("two keys are the same")
	}
	if got := PrefixOf(key); got != key[:9] {
		t.Errorf("shown as %q", got)
	}
	// What a key was hashed to before must still find it.
	const kept = "1576a45ec7463b2ee74abf47074d5137824dc3600b5e87b90a1963292762bd9b"
	if got := HashOf("kf_abcdefghijklmnopqrstuvwxyz"); got != kept {
		t.Errorf("hashed as %q, want %q", got, kept)
	}
	if HashOf(key) == HashOf(NewKey()) {
		t.Error("two keys are hashed alike")
	}
	for sent, want := range map[string]bool{
		"": false, "kf_": false, "kf_abcdefghijklmnop": false, "kf_abcdefghijklmnopq": true, "sk_abcdefghijklmnopqrstuvwxyz": false,
	} {
		if MayBeKey(sent) != want {
			t.Errorf("%q may be a key: %v", sent, !want)
		}
	}
}

func TestKeyName(t *testing.T) {
	long := strings.Repeat("መ", 60)
	for given, want := range map[string]string{
		"  Warehouse \t system ": "Warehouse system", long: long, "": "", " \n": "", long + "መ": "",
	} {
		got, err := KeyName(given)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("KeyName(%q) = %q, %v", given, got, err)
		}
	}
}
