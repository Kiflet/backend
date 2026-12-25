package appversion

import (
	"maps"
	"testing"
)

func TestParse(t *testing.T) {
	for setting, want := range map[string]ByPlatform{
		"":                         {},
		"1.4.0":                    {"android": "1.4.0", "ios": "1.4.0"},
		"android=1.4.0":            {"android": "1.4.0"},
		"android=1.4.0, ios=1.5.2": {"android": "1.4.0", "ios": "1.5.2"},
	} {
		got, err := Parse(setting)
		if err != nil || !maps.Equal(got, want) {
			t.Errorf("Parse(%q) = %v, %v, want %v", setting, got, err, want)
		}
	}
	for _, setting := range []string{"1.4", "latest", "windows=1.4.0", "android=", "android=1.4.0,", "1.-4.0"} {
		if got, err := Parse(setting); err == nil {
			t.Errorf("Parse(%q) = %v, want it refused", setting, got)
		}
	}
}

func TestBelow(t *testing.T) {
	minimum := ByPlatform{"android": "1.10.0"}
	for _, tc := range []struct {
		platform, version string
		want              bool
	}{
		{"android", "1.9.9", true},
		{"android", "0.12.0", true},
		{"android", "1.10.0", false},
		{"android", "1.10.1", false},
		{"android", "2.0.0", false},
		{"android", "1.10.0-preview.3", false},
		{"android", "1.9.0+44", true},
		{"ios", "0.1.0", false},     // none asked for
		{"", "", false},             // the PWA
		{"android", "", false},      // can't be read
		{"android", "1.9", false},   // can't be read
		{"android", "newer", false}, // can't be read
	} {
		if got := minimum.Below(tc.platform, tc.version); got != tc.want {
			t.Errorf("%s %q below 1.10.0: %v, want %v", tc.platform, tc.version, got, tc.want)
		}
	}
}
