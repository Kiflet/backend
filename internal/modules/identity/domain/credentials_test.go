package domain

import (
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestCheckPIN(t *testing.T) {
	for _, pin := range []string{"2580", "13579", "904172", "1122"} {
		if err := CheckPIN(pin); err != nil {
			t.Errorf("%q: %v", pin, err)
		}
	}
	for why, pin := range map[string]string{
		"none": "", "short": "123", "long": "1234567", "one digit": "1111", "up": "1234", "up, long": "123456",
		"down": "4321", "a letter": "12a4", "a letter first": "x258", "Ethiopic digits": "፩፪",
	} {
		if err, _ := apperror.As(CheckPIN(pin)); err == nil || err.Field != "new_pin" {
			t.Errorf("%s (%q): %v", why, pin, err)
		}
	}
}

func TestCheckPassword(t *testing.T) {
	for name, c := range map[string]struct {
		password string
		says     string
	}{
		"none":                        {"", "Use at least 8 characters."},
		"short":                       {"seven77", "Use at least 8 characters."},
		"long enough":                 {"eight888", ""},
		"in Amharic, counted as said": {"የይለፍቃልነው", ""},
		"as long as may be":           {strings.Repeat("x", 72), ""},
		"longer than bcrypt reads":    {strings.Repeat("x", 73), "Use at most 72 characters."},
		"longer in Amharic":           {strings.Repeat("የ", 25), "Use at most 72 characters."},
	} {
		t.Run(name, func(t *testing.T) {
			err, _ := apperror.As(CheckPassword(c.password))
			if c.says == "" {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if err == nil || err.Message != c.says || err.Field != "new_password" {
				t.Errorf("%v, want %q", err, c.says)
			}
		})
	}
}
