package app

import (
	"slices"
	"testing"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/pkg/payments"
)

// TestOutsideServices: the operators are told which of the companies that the app works
// through are only played, and by what.
func TestOutsideServices(t *testing.T) {
	const sandbox = "http://sandbox"
	for _, tt := range []struct {
		name                  string
		sms, mail, pays, play string
		pretend               []string
		want                  []string
	}{
		{"all real", "ethio", "smtp", "telebirr", "", nil, []string{"live", "live", "live"}},
		{
			"stand-ins", config.Mock, config.Mock, config.Mock, "", []string{"sms", "email", "payments"},
			[]string{"simulated", "simulated", "simulated"},
		},
		{"the sandbox, which plays no email", "ethio", "smtp", "telebirr", sandbox, nil, []string{"sandbox", "live", "sandbox"}},
		{"the sandbox, with no payments", "ethio", "smtp", config.None, sandbox, nil, []string{"sandbox", "live", "live"}},
		{
			"the sandbox, with a stand-in for texts", config.Mock, "smtp", "telebirr", sandbox, []string{"sms"},
			[]string{"simulated", "live", "sandbox"},
		},
	} {
		cfg := &config.Config{
			SMS: config.SMS{Provider: tt.sms}, Mail: config.Mail{Provider: tt.mail},
			Payments: config.Payments{Provider: tt.pays}, SandboxURL: tt.play,
		}
		if got := simulated(cfg, []payments.Provider{}); tt.pays != config.Mock && !slices.Equal(got, tt.pretend) {
			t.Errorf("%s: %v only pretend, want %v", tt.name, got, tt.pretend)
		}
		var states []string
		for _, s := range outsideServices(cfg, tt.pretend) {
			states = append(states, string(s.State))
		}
		if !slices.Equal(states, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, states, tt.want)
		}
	}
}

// TestNewServer: a server that keeps its files on its own disk can say what is left there.
func TestNewServer(t *testing.T) {
	cfg := &config.Config{Storage: config.Storage{Type: config.LocalDisk, Path: t.TempDir()}}
	s, err := newServer(cfg, modules{}, "abc", func() int { return 2 })
	if err != nil || s.Version != "abc" || s.Schema < 20261115000100 || s.Dashboards() != 2 || !s.Files.OnDisk {
		t.Fatalf("%+v, %v", s, err)
	}
	if _, total, err := s.Files.Room(); err != nil || total == 0 {
		t.Errorf("the disk: %d, %v", total, err)
	}
	cfg.Storage = config.Storage{Type: "s3", S3: config.S3{Bucket: "kiflet"}}
	if s, err = newServer(cfg, modules{}, "abc", nil); err != nil || s.Files.OnDisk || s.Files.Bucket != "kiflet" {
		t.Errorf("with a bucket: %+v, %v", s.Files, err)
	}
}
