package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "http://localhost:8080" {
		t.Errorf("PublicURL = %q", c.PublicURL)
	}
	if c.Timezone.String() != "Africa/Addis_Ababa" {
		t.Errorf("Timezone = %v", c.Timezone)
	}
	if len(c.Secret) < 32 {
		t.Errorf("generated secret too short: %d", len(c.Secret))
	}
	if c.SecureCookies() {
		t.Error("cookies over plain http must not be marked Secure")
	}
}

func TestSecretIsPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys", "secret")
	t.Setenv("APP_SECRET_FILE", path)
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Secret) != string(b.Secret) {
		t.Error("the generated secret should be reused on the next start")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("secret file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestShortSecretRejected(t *testing.T) {
	t.Setenv("APP_SECRET", "too-short")
	if _, err := Load(); err == nil {
		t.Error("a short APP_SECRET should be rejected")
	}
}

func TestProductionRequiresPublicURL(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("BILLING_BANK_DETAILS", "Commercial Bank of Ethiopia, account 1000123456789, Kiflet PLC")
	if _, err := Load(); err == nil {
		t.Error("production without PUBLIC_URL should fail")
	}
	t.Setenv("PUBLIC_URL", "http://app.example.et")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Errorf("production over plain HTTP: %v, want it refused", err)
	}
	t.Setenv("PUBLIC_URL", "https://app.example.et/")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://app.example.et" || !c.SecureCookies() {
		t.Errorf("PublicURL = %q, secure = %v", c.PublicURL, c.SecureCookies())
	}
}

func TestDatabaseConns(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	for value, want := range map[string]int{"": 20, "40": 40, "4": 0, "2000": 0, "many": 0} {
		t.Setenv("DB_MAX_CONNS", value)
		c, err := Load()
		switch {
		case want == 0 && (err == nil || !strings.Contains(err.Error(), "DB_MAX_CONNS")):
			t.Errorf("DB_MAX_CONNS=%q: error %v, want it refused", value, err)
		case want != 0 && err != nil:
			t.Errorf("DB_MAX_CONNS=%q: %v", value, err)
		case want != 0 && c.Database.MaxConns != want:
			t.Errorf("DB_MAX_CONNS=%q: %d connections, want %d", value, c.Database.MaxConns, want)
		}
	}
}

// TestProductionStorageIsReachable: uploads are signed for an address phones
// can reach, never for the store's name on the server's own network.
func TestProductionStorageIsReachable(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("BILLING_BANK_DETAILS", "Commercial Bank of Ethiopia, account 1000123456789, Kiflet PLC")
	t.Setenv("PUBLIC_URL", "https://app.example.et")
	for _, tc := range []struct {
		name, environment, storage, endpoint, public string
		want                                         string
		refused                                      bool
	}{
		{"Garage beside the app", "production", "s3", "http://garage:3900", "", "https://files.app.example.et", false},
		{"a private address", "production", "s3", "http://10.0.0.4:3900", "", "https://files.app.example.et", false},
		{"an address of its own", "production", "s3", "http://garage:3900", "https://files.example.et/", "https://files.example.et", false},
		{"a hosted store", "production", "s3", "https://s3.eu-central-1.example.com", "", "", false},
		{"AWS", "production", "s3", "", "", "", false},
		{"files on the disk", "production", "local", "", "", "", false},
		{"development", "development", "s3", "http://localhost:3900", "", "", false},
		{"a private public address", "production", "s3", "http://garage:3900", "https://garage:3900", "", true},
		{"plain HTTP, which phones refuse", "production", "s3", "http://garage:3900", "http://files.example.et", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVIRONMENT", tc.environment)
			t.Setenv("STORAGE_TYPE", tc.storage)
			t.Setenv("S3_ENDPOINT", tc.endpoint)
			t.Setenv("S3_PUBLIC_ENDPOINT", tc.public)
			c, err := Load()
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "S3_PUBLIC_ENDPOINT") {
					t.Fatalf("error %v, want S3_PUBLIC_ENDPOINT refused", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Storage.S3.PublicEndpoint != tc.want {
				t.Errorf("S3PublicEndpoint = %q, want %q", c.Storage.S3.PublicEndpoint, tc.want)
			}
		})
	}
}

func TestDriverAppVersions(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("DRIVER_APP_MINIMUM", "1.2.0")
	t.Setenv("DRIVER_APP_RECOMMENDED", "android=1.4.0")
	c, err := Load()
	if err != nil || c.DriverApp.Minimum["ios"] != "1.2.0" || c.DriverApp.Recommended["android"] != "1.4.0" {
		t.Fatalf("minimum %v, recommended %v, %v", c.DriverApp.Minimum, c.DriverApp.Recommended, err)
	}
	t.Setenv("DRIVER_APP_RECOMMENDED", "1.1.0")
	if _, err := Load(); err == nil {
		t.Error("recommending a version the server refuses was accepted")
	}
	t.Setenv("DRIVER_APP_MINIMUM", "new")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DRIVER_APP_MINIMUM") {
		t.Errorf("a minimum that isn't a version: %v", err)
	}
}

func TestBadTimezone(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("APP_TIMEZONE", "Mars/Olympus")
	if _, err := Load(); err == nil {
		t.Error("an unknown time zone should fail")
	}
}

// TestYesOrNo: a setting that is true or false is its default when it isn't
// set, and refused, by its name, when it is anything else.
func TestYesOrNo(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	for key, c := range map[string]struct {
		def  bool
		read func(*Config) bool
	}{
		"TRUST_PROXY":             {false, func(c *Config) bool { return c.HTTP.TrustProxy }},
		"DEV_RELOAD":              {false, func(c *Config) bool { return c.HTTP.DevReload }},
		"AUTO_MIGRATE":            {true, func(c *Config) bool { return c.Database.AutoMigrate }},
		"ALLOW_MOCK_PROVIDERS":    {false, func(c *Config) bool { return c.AllowMockProviders }},
		"WEBHOOK_PRIVATE_TARGETS": {true, func(c *Config) bool { return c.PrivateWebhooks }},
		"S3_USE_SSL":              {true, func(c *Config) bool { return c.Storage.S3.UseSSL }},
		"S3_FORCE_PATH_STYLE":     {false, func(c *Config) bool { return c.Storage.S3.ForcePathStyle }},
	} {
		t.Run(key, func(t *testing.T) {
			for value, want := range map[string]bool{"": c.def, "true": true, "false": false, "1": true, "0": false} {
				t.Setenv(key, value)
				cfg, err := Load()
				if err != nil || c.read(cfg) != want {
					t.Errorf("%q: %v, want %v", value, err, want)
				}
			}
			for _, value := range []string{"yes", "no", "on", "true "} {
				t.Setenv(key, value)
				if _, err := Load(); err == nil || !strings.Contains(err.Error(), key+" must be true or false") {
					t.Errorf("%q: %v", value, err)
				}
			}
		})
	}
}

func TestProvidersDefaultToMocksInDevelopment(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("PORT", "8090")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.MockedProviders(); len(got) != 4 {
		t.Errorf("MockedProviders = %v, want SMS, email, payments and push notifications", got)
	}
	if c.Mail.From != "Kiflet <no-reply@localhost>" {
		t.Errorf("MailFrom = %q", c.Mail.From)
	}
}

func TestProductionHasNoPaymentStandIn(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("PUBLIC_URL", "https://kiflet.example.et/")
	if _, err := Load(); err == nil {
		t.Error("production with no way to pay should fail")
	}
	t.Setenv("BILLING_BANK_DETAILS", "Commercial Bank of Ethiopia, account 1000123456789, Kiflet PLC")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Payments.Provider != "none" {
		t.Errorf("PaymentProvider = %q, want none", c.Payments.Provider)
	}
	if c.Mail.From != "Kiflet <no-reply@kiflet.example.et>" {
		t.Errorf("MailFrom = %q", c.Mail.From)
	}
	t.Setenv("PAYMENT_PROVIDER", "paypal")
	if _, err := Load(); err == nil {
		t.Error("an unknown PAYMENT_PROVIDER should be rejected")
	}
}

func TestSupportTelegram(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	for in, want := range map[string]string{"@kiflet_support": "kiflet_support", "https://t.me/KifletHelp": "KifletHelp", "": ""} {
		t.Setenv("SUPPORT_TELEGRAM", in)
		c, err := Load()
		if err != nil || c.Support.Telegram != want {
			t.Errorf("%q: %q, %v; want %q", in, c.Support.Telegram, err, want)
		}
	}
	t.Setenv("SUPPORT_TELEGRAM", "no spaces allowed")
	if _, err := Load(); err == nil {
		t.Error("a username with spaces was taken")
	}
}
