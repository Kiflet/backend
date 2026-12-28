package config

import (
	"fmt"
	"regexp"
	"strings"
)

// Support is how companies reach the people who run Kiflet. Each way but the
// email is left off the Help page when empty.
type Support struct {
	// Email is shown on invoices and is the sender companies see for support
	// answers.
	Email string
	Phone string
	// Telegram is a username, without the @.
	Telegram string
	Hours    string
}

// telegramName is a Telegram username.
var telegramName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{4,31}$`)

func loadSupport(c *Config) error {
	telegram := strings.TrimSpace(text("SUPPORT_TELEGRAM", ""))
	c.Support = Support{
		Email:    text("SUPPORT_EMAIL", "support@"+c.publicHost()),
		Phone:    text("SUPPORT_PHONE", ""),
		Telegram: strings.TrimPrefix(strings.TrimPrefix(telegram, "https://t.me/"), "@"),
		Hours:    text("SUPPORT_HOURS", ""),
	}
	if t := c.Support.Telegram; t != "" && !telegramName.MatchString(t) {
		return fmt.Errorf("SUPPORT_TELEGRAM must be a Telegram username (5 to 32 letters, digits or _), not %q", t)
	}
	return nil
}
