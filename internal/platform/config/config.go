// Package config loads the deployment's settings from the environment. They
// come in groups, a file for each, which also checks them: a deployment that
// would fail later is refused as it starts, by the name of the setting.
package config

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is the deployment's settings. Every value has a default that works
// for local development; production needs at least DATABASE_URL and
// PUBLIC_URL.
type Config struct {
	Environment string
	AppName     string
	// PublicURL is the origin people reach the app at, used in links sent by
	// SMS and to decide whether cookies are Secure.
	PublicURL string
	Timezone  *time.Location
	// Secret keys one-time codes and signed cookies. Generated into SecretFile
	// on first start when not set.
	Secret     []byte
	SecretFile string
	// Roles are the parts of Kiflet this process runs (ROLES, or `serve
	// --roles`): web (the APIs and live updates), worker (texts, email,
	// webhooks, GPS fixes), scheduler (the timed jobs) and relay (the event
	// outbox). All of them by default.
	Roles Roles

	HTTP       HTTP
	Monitoring Monitoring
	Database   Database
	Storage    Storage
	Queues     Queues
	// RedisURL connects to Redis (redis://:password@host:6379/0). With it,
	// the per-address and per-key request limits are shared by every
	// instance; empty, each instance counts its own.
	RedisURL string

	SMS      SMS
	Push     Push
	Mail     Mail
	Payments Payments
	// AllowMockProviders lets a production deployment start with stand-in
	// SMS, email or payments, for a demo or staging site.
	AllowMockProviders bool
	// SandboxURL is the provider sandbox's address, set when the providers'
	// settings point at it, so that pages can link to its simulated phones.
	SandboxURL string

	DriverApp DriverApp
	Support   Support
	// RetainShipmentDays is how long a delivered or cancelled shipment keeps
	// its customer details, signatures and photos (FR-041).
	RetainShipmentDays int
	// PrivateWebhooks lets companies' webhooks go to private and loopback
	// addresses and over plain HTTP. It defaults to on in development, to
	// try webhooks against a receiver on the same machine, and off in
	// production, where it would let a company reach the server's own
	// network.
	PrivateWebhooks bool
}

// Load reads the environment.
func Load() (*Config, error) {
	c := &Config{}
	// In order: a group may use what those before it loaded.
	for _, load := range []func(*Config) error{
		loadHTTP, loadApp, loadMonitoring, loadDatabase, loadStorage, loadQueues,
		loadSMS, loadPush, loadMail, loadDriverApp, loadSupport,
		loadSecret, loadPayments,
	} {
		if err := load(c); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func loadApp(c *Config) (err error) {
	c.Environment = text("ENVIRONMENT", "development")
	c.AppName = text("APP_NAME", "Kiflet")
	c.PublicURL = address("PUBLIC_URL")
	if c.PublicURL == "" {
		c.PublicURL = "http://localhost:" + c.HTTP.Port
	}
	c.RedisURL = text("REDIS_URL", "")
	c.SandboxURL = address("SANDBOX_URL")
	if c.AllowMockProviders, err = yes("ALLOW_MOCK_PROVIDERS", false); err != nil {
		return err
	}
	if c.PrivateWebhooks, err = yes("WEBHOOK_PRIVATE_TARGETS", !c.IsProduction()); err != nil {
		return err
	}
	if c.Timezone, err = time.LoadLocation(text("APP_TIMEZONE", "Africa/Addis_Ababa")); err != nil {
		return fmt.Errorf("APP_TIMEZONE: %w", err)
	}
	if c.Roles, err = ParseRoles(text("ROLES", "all")); err != nil {
		return err
	}
	c.RetainShipmentDays, err = number("RETAIN_SHIPMENT_DAYS", 365, atLeast(30), "a number of days, at least 30")
	if err != nil {
		return err
	}
	switch {
	case !c.IsProduction():
		return nil
	case strings.HasPrefix(c.PublicURL, "http://localhost"):
		return errors.New("PUBLIC_URL must be set in production")
	case !strings.HasPrefix(c.PublicURL, "https://"):
		// Over plain HTTP, sign-in cookies can't be marked Secure and
		// browsers refuse the driver app its service worker, so it stops
		// working offline.
		return fmt.Errorf("PUBLIC_URL must be an https:// address in production, not %q", c.PublicURL)
	}
	return nil
}

func loadSecret(c *Config) (err error) {
	c.SecretFile = text("APP_SECRET_FILE", "keys/app_secret")
	if s := os.Getenv("APP_SECRET"); s != "" {
		if len(s) < 32 {
			return errors.New("APP_SECRET must be at least 32 characters")
		}
		c.Secret = []byte(s)
		return nil
	}
	if c.Secret, err = keptSecret(c.SecretFile); err != nil {
		return fmt.Errorf("app secret: %w", err)
	}
	return nil
}

// keptSecret is the secret in the file, which it makes if there is none.
func keptSecret(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: the secret file the operator names
		s := strings.TrimSpace(string(b))
		if len(s) >= 32 {
			return []byte(s), nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	s := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(s+"\n"), 0o600); err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// IsProduction reports whether this is a production deployment.
func (c *Config) IsProduction() bool { return c.Environment == "production" }

// SecureCookies reports whether cookies must be HTTPS-only.
func (c *Config) SecureCookies() bool { return strings.HasPrefix(c.PublicURL, "https://") }

// MockedProviders lists the services that only print to the terminal.
func (c *Config) MockedProviders() []string {
	var out []string
	for _, p := range []struct{ provider, name string }{
		{c.SMS.Provider, "SMS"},
		{c.Mail.Provider, "email"},
		{c.Payments.Provider, "payments"},
		{c.Push.Provider, "push notifications"},
	} {
		if p.provider == Mock {
			out = append(out, p.name)
		}
	}
	return out
}

// publicHost is the host people reach the app at, for its addresses.
func (c *Config) publicHost() string {
	host := c.PublicURL
	if _, after, ok := strings.Cut(host, "://"); ok {
		host = after
	}
	if i := strings.IndexAny(host, "/:"); i >= 0 {
		host = host[:i]
	}
	return cmp.Or(host, "localhost")
}
