package config

import (
	"fmt"
	"slices"
	"strings"
)

// Providers that aren't one company's name.
const (
	// Mock is a stand-in, which prints to the terminal or plays the
	// provider's part.
	Mock = "mock"
	// None is no provider: the app does without.
	None = "none"
)

// SMS is how texts are sent and received.
type SMS struct {
	// Provider is mock (printed to the terminal) or ethiotelecom.
	Provider string
	// Number is the one people text, shown in the instructions.
	Number string
	// InboundSecret is in the address the gateway delivers texts to.
	InboundSecret string
	EthioTelecom  EthioTelecom
	// CodesPerDay is how many verification codes (sign-up, PIN and password
	// resets, track by phone) the platform texts in 24 hours at most; 0
	// means no limit.
	CodesPerDay int
}

// EthioTelecom is the account with Ethio telecom's SMS gateway.
type EthioTelecom struct {
	APIURL   string
	APIKey   string
	SenderID string
}

func loadSMS(c *Config) (err error) {
	c.SMS = SMS{
		Provider:      text("SMS_PROVIDER", Mock),
		Number:        text("SMS_NUMBER", ""),
		InboundSecret: text("SMS_INBOUND_SECRET", ""),
		EthioTelecom: EthioTelecom{
			APIURL:   text("ETHIO_TELECOM_API_URL", ""),
			APIKey:   text("ETHIO_TELECOM_API_KEY", ""),
			SenderID: text("ETHIO_TELECOM_SENDER_ID", ""),
		},
	}
	if c.SMS.Number == "" && c.SMS.Provider == Mock {
		// A stand-in short code, so the SMS instructions show in development.
		c.SMS.Number = "6060"
	}
	c.SMS.CodesPerDay, err = number("OTP_DAILY_BUDGET", 2000, atLeast(0), "a number of codes, or 0 for no limit")
	return err
}

// Push is how notifications reach drivers' phones.
type Push struct {
	// Provider is mock (printed to the terminal), expo, or none.
	Provider string
	// ExpoAccessToken goes with each request when Expo's account asks for it.
	ExpoAccessToken string
	// ExpoURL is the service, empty for Expo's own.
	ExpoURL string
}

func loadPush(c *Config) error {
	c.Push = Push{
		Provider:        strings.ToLower(text("PUSH_PROVIDER", c.mockOrNone())),
		ExpoAccessToken: text("EXPO_ACCESS_TOKEN", ""),
		ExpoURL:         text("EXPO_PUSH_URL", ""),
	}
	if !slices.Contains([]string{Mock, "expo", None}, c.Push.Provider) {
		return fmt.Errorf("PUSH_PROVIDER is %q; it must be expo, mock or none", c.Push.Provider)
	}
	return nil
}

// mockOrNone is the provider when none is named: a stand-in in development
// only.
func (c *Config) mockOrNone() string {
	if c.IsProduction() {
		return None
	}
	return Mock
}

// Mail is how email is sent.
type Mail struct {
	// Provider is mock (printed to the terminal) or smtp.
	Provider string
	From     string
	SMTP     SMTP
}

// SMTP is the mail server.
type SMTP struct {
	Addr     string
	Username string
	Password string
}

func loadMail(c *Config) error {
	c.Mail = Mail{
		Provider: text("MAIL_PROVIDER", Mock),
		From:     text("MAIL_FROM", fmt.Sprintf("%s <no-reply@%s>", c.AppName, c.publicHost())),
		SMTP: SMTP{
			Addr:     text("SMTP_ADDR", ""),
			Username: text("SMTP_USERNAME", ""),
			Password: text("SMTP_PASSWORD", ""),
		},
	}
	return nil
}
