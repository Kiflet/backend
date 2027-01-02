package sms

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/logger"
)

func TestInternational(t *testing.T) {
	for _, tt := range []struct{ number, want string }{
		{"+251912345678", "+251912345678"},
		{"251912345678", "+251912345678"},
		{"0912345678", "+251912345678"},
		{"0712345678", "+251712345678"},
		{"912345678", "+251912345678"},
		{"712345678", "+251712345678"},
		{"", ""},
		{"123", ""},
		{"+1234567890123", ""},
		{"+25191234567", ""},
		{"25191234567", ""},
		{"0812345678", ""},
		{"812345678", ""},
	} {
		got, err := international(tt.number)
		if got != tt.want || (tt.want == "") != errors.Is(err, ErrInvalidPhone) {
			t.Errorf("%q: %q, %v; want %q", tt.number, got, err, tt.want)
		}
	}
}

func TestNew(t *testing.T) {
	account := EthioTelecomConfig{URL: "https://sms.example.com", APIKey: "key", SenderID: "KIFLET"}
	for name, tt := range map[string]struct {
		cfg  Config
		want string
	}{
		"the gateway":             {Config{Provider: "ethiotelecom", EthioTelecom: account}, "ethiotelecom"},
		"the stand-in":            {Config{Provider: "mock"}, "mock"},
		"the gateway, no address": {Config{Provider: "ethiotelecom", EthioTelecom: EthioTelecomConfig{APIKey: "key"}}, ""},
		"the gateway, no key":     {Config{Provider: "ethiotelecom", EthioTelecom: EthioTelecomConfig{URL: account.URL}}, ""},
		"one there isn't":         {Config{Provider: "pigeon"}, ""},
	} {
		p, err := New(tt.cfg, logger.Discard())
		if tt.want == "" {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		if err != nil || p.Name() != tt.want {
			t.Errorf("%s: %v, %v", name, p, err)
		}
	}
}

func TestMock(t *testing.T) {
	out := console.New(nil, time.Now)
	m := NewMock(out)
	first, err := m.Send(t.Context(), "0912345678", "Your code is 482913.")
	if err != nil || !strings.HasPrefix(first, "mock-") {
		t.Fatalf("%q, %v", first, err)
	}
	if it, ok := out.Last("sms", "0912345678"); !ok || it.Body != "Your code is 482913." || it.At.IsZero() {
		t.Errorf("printed %+v", it)
	}
	if second, err := m.Send(t.Context(), "0912345678", "Again."); err != nil || second == first {
		t.Errorf("a second message has the first's ID: %q, %v", second, err)
	}
	if _, err := m.Send(t.Context(), "invalid", "No."); !errors.Is(err, ErrRejected) || !errors.Is(err, ErrInvalidPhone) {
		t.Errorf("to a number that can't be one: %v", err)
	}
	if n := len(out.Items()); n != 2 {
		t.Errorf("printed %d messages, want 2", n)
	}
}
