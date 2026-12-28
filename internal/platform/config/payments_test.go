package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPaymentProviders: a provider is offered only with all its settings,
// and the operator is told which are missing.
func TestPaymentProviders(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	for _, tc := range []struct {
		name, provider string
		env            map[string]string
		want           string
		refused        string
	}{
		{name: "none", provider: "none"},
		{name: "stand-ins", provider: "mock"},
		{
			name: "as people write a list", provider: "CBEBirr, ",
			refused: `PAYMENT_PROVIDER offers cbebirr, which needs CBEBIRR_MERCHANT_ID, CBEBIRR_CALLBACK_USERNAME, CBEBIRR_CALLBACK_PASSWORD`,
		},
		{
			name: "one with its settings", provider: "CBEBirr", want: "cbebirr",
			env: map[string]string{"CBEBIRR_MERCHANT_ID": "1", "CBEBIRR_CALLBACK_USERNAME": "u", "CBEBIRR_CALLBACK_PASSWORD": "p"},
		},
		{
			name: "one twice", provider: "cbebirr,cbebirr", refused: "lists cbebirr twice",
			env: map[string]string{"CBEBIRR_MERCHANT_ID": "1", "CBEBIRR_CALLBACK_USERNAME": "u", "CBEBIRR_CALLBACK_PASSWORD": "p"},
		},
		{name: "one without its settings", provider: "telebirr", refused: "TELEBIRR_MERCHANT_CODE"},
		{name: "one it doesn't know", provider: "paypal", refused: "want mock, none, or telebirr and cbebirr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PAYMENT_PROVIDER", tc.provider)
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			c, err := Load()
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("error %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(c.Payments.Providers(), ","); got != tc.want {
				t.Errorf("providers %q, want %q", got, tc.want)
			}
		})
	}
}
