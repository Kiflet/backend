package domain

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestIsPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"196.188.0.1":           true, // Ethio telecom
		"8.8.8.8":               true,
		"2a00:1450:4001:80b::1": true,
		"127.0.0.1":             false,
		"10.0.0.5":              false,
		"172.17.0.1":            false, // Docker's bridge
		"192.168.1.10":          false,
		"169.254.169.254":       false, // cloud metadata
		"100.64.0.1":            false,
		"192.0.0.8":             false,
		"198.18.0.1":            false,
		"0.0.0.0":               false,
		"0.1.2.3":               false,
		"::1":                   false,
		"fd00::1":               false,
		"fe80::1":               false,
		"2001:db8::1":           false,
		"::ffff:127.0.0.1":      false,
		"64:ff9b::a00:1":        false,
		"240.0.0.1":             false,
		"255.255.255.255":       false,
		"224.0.0.1":             false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: public %v, want %v", addr, got, want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	const (
		full      = "Enter the full address, starting with https://."
		password  = "Leave the user name and password out of the address: check the signature instead."
		encrypted = "The address must start with https://, so that what is sent can't be read on the way."
		public    = "The address must be on the public internet."
	)
	for given, want := range map[string]struct{ production, development string }{
		"https://erp.example.com/hooks/kiflet":                     {"", ""},
		"https://erp.example.com:8443/x?y=1":                       {"", ""},
		"https://196.188.0.1/hooks":                                {"", ""},
		"http://erp.example.com/hooks":                             {encrypted, ""},
		"http://127.0.0.1:9000/hooks":                              {encrypted, ""},
		"https://localhost/hooks":                                  {public, ""},
		"https://erp.localhost/hooks":                              {public, ""},
		"https://ERP.Local/hooks":                                  {public, ""},
		"https://db.internal/hooks":                                {public, ""},
		"https://intranet/hooks":                                   {public, ""},
		"https://127.0.0.1/hooks":                                  {public, ""},
		"https://[::1]/hooks":                                      {public, ""},
		"https://10.1.2.3/hooks":                                   {public, ""},
		"https://169.254.169.254/latest":                           {public, ""},
		"https://user:pw@erp.example.com/":                         {password, password},
		"ftp://erp.example.com/":                                   {full, full},
		"erp.example.com/hooks":                                    {full, full},
		"https:erp.example.com":                                    {full, full},
		"https://erp.example.com/%zz":                              {full, full},
		"":                                                         {full, full},
		"https://erp.example.com/" + strings.Repeat("a", 500-24):   {"", ""},
		"https://erp.example.com/" + strings.Repeat("a", 500-24+1): {full, full},
	} {
		for anywhere, message := range map[bool]string{false: want.production, true: want.development} {
			got, err := CheckURL(given, anywhere)
			switch refused, _ := apperror.As(err); {
			case message == "" && (err != nil || got != given):
				t.Errorf("%q, anywhere %v: kept as %q, %v", given, anywhere, got, err)
			case message != "" && (refused == nil || refused.Message != message || refused.Field != "url"):
				t.Errorf("%q, anywhere %v: %v, want %q", given, anywhere, err, message)
			}
		}
	}
	if got, err := CheckURL("  https://erp.example.com/hooks#top ", false); err != nil || got != "https://erp.example.com/hooks" {
		t.Errorf("kept as %q, %v", got, err)
	}
}
