// Package sms hands text messages to whoever carries them to phones: a gateway in
// production, or the terminal in development.
package sms

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kiflet/backend/pkg/console"
)

var (
	// ErrInvalidPhone is a number that can't be an Ethiopian mobile's.
	ErrInvalidPhone = errors.New("invalid phone number format")
	// ErrRejected is a message the gateway will never take, such as one to
	// a number it doesn't serve. Sending it again won't help.
	ErrRejected = errors.New("the gateway rejected the message")
)

// Provider carries messages to phones.
type Provider interface {
	Name() string
	// Send hands a message to the gateway and returns the gateway's ID for
	// it, which its delivery report names. Each call is one attempt.
	Send(ctx context.Context, to, message string) (string, error)
}

// Config selects and configures a provider.
type Config struct {
	// Provider is "ethiotelecom" or "mock".
	Provider     string
	EthioTelecom EthioTelecomConfig
	// Console is where the stand-in prints messages.
	Console *console.Console
	Now     func() time.Time
}

// New returns the configured provider. Opt-outs, pacing and retries across
// restarts are the caller's: Kiflet's outbox handles them.
func New(cfg Config, log *slog.Logger) (Provider, error) {
	switch cfg.Provider {
	case "ethiotelecom":
		if cfg.EthioTelecom.URL == "" || cfg.EthioTelecom.APIKey == "" {
			return nil, errors.New("missing Ethio Telecom configuration")
		}
		return NewEthioTelecom(cfg.EthioTelecom, cfg.Now, log), nil
	case "mock":
		return NewMock(cfg.Console), nil
	default:
		return nil, fmt.Errorf("unknown SMS provider: %s", cfg.Provider)
	}
}

// international is a mobile number as gateways take it (+251…), from any of the forms that
// people write it in.
func international(number string) (string, error) {
	begins := func(prefixes ...string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(number, p) {
				return true
			}
		}
		return false
	}
	switch {
	case len(number) == 13 && begins("+251"):
		return number, nil
	case len(number) == 12 && begins("251"):
		return "+" + number, nil
	case len(number) == 10 && begins("09", "07"):
		return "+251" + number[1:], nil
	case len(number) == 9 && begins("9", "7"):
		return "+251" + number, nil
	}
	return "", ErrInvalidPhone
}
