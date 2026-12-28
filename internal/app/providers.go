package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/console"
	"github.com/kiflet/backend/pkg/mail"
	"github.com/kiflet/backend/pkg/payments"
	"github.com/kiflet/backend/pkg/push"
	"github.com/kiflet/backend/pkg/sms"
	"github.com/kiflet/backend/pkg/storage"
	"github.com/kiflet/backend/pkg/tracing"
)

// providers are the companies the app works through: each the real one or a
// stand-in, as the settings say.
type providers struct {
	payments []payments.Provider
	storage  storage.Storage
	sms      sms.SMSProvider
	mail     mail.Sender
	// push is nil when no one carries notifications to drivers' phones.
	push push.Sender
}

// refuseStandIns stops a production deployment that would send nothing and
// take no money, unless its settings say it is a demo.
func refuseStandIns(cfg *config.Config) error {
	if !cfg.IsProduction() || cfg.AllowMockProviders {
		return nil
	}
	if mocked := cfg.MockedProviders(); len(mocked) > 0 {
		return fmt.Errorf("%s would be stand-ins in production, sending nothing and taking no money: "+
			"configure real providers, or set ALLOW_MOCK_PROVIDERS=true for a demo site", strings.Join(mocked, ", "))
	}
	if cfg.SandboxURL != "" {
		return errors.New("SANDBOX_URL is set, so the providers are the sandbox, " +
			"which sends no texts and takes no money: unset it in production, " +
			"or set ALLOW_MOCK_PROVIDERS=true for a demo site")
	}
	return nil
}

// newProviders makes them; the stand-ins print to out.
func newProviders(cfg *config.Config, out *console.Console, log *slog.Logger) (p providers, err error) {
	if p.payments, err = paymentProviders(cfg); err != nil {
		return p, fmt.Errorf("payments: %w", err)
	}
	if p.storage, err = newStorage(cfg.Storage); err != nil {
		return p, fmt.Errorf("storage: %w", err)
	}
	// Opt-outs and pacing live in the service's outbox.
	p.sms, err = sms.NewProvider(sms.Config{
		Provider:             sms.ProviderType(cfg.SMS.Provider),
		EthioTelecomAPIURL:   cfg.SMS.EthioTelecom.APIURL,
		EthioTelecomAPIKey:   cfg.SMS.EthioTelecom.APIKey,
		EthioTelecomSenderID: cfg.SMS.EthioTelecom.SenderID,
		Console:              out,
	}, component(log, "sms"))
	if err != nil {
		return p, fmt.Errorf("sms: %w", err)
	}
	server := cfg.Mail.SMTP
	p.mail, err = mail.New(mail.Config{
		Provider: cfg.Mail.Provider, Console: out,
		SMTP: mail.SMTP{Addr: server.Addr, Username: server.Username, Password: server.Password, From: cfg.Mail.From},
	})
	if err != nil {
		return p, fmt.Errorf("email: %w", err)
	}
	p.push = pushSender(cfg.Push, out)
	return p, nil
}

func newStorage(cfg config.Storage) (storage.Storage, error) {
	return storage.New(&storage.Config{
		Type:             cfg.Type,
		LocalPath:        cfg.Path,
		S3Bucket:         cfg.S3.Bucket,
		S3Region:         cfg.S3.Region,
		S3Endpoint:       cfg.S3.Endpoint,
		S3AccessKey:      cfg.S3.AccessKey,
		S3SecretKey:      cfg.S3.SecretKey,
		S3UseSSL:         cfg.S3.UseSSL,
		S3ForcePathStyle: cfg.S3.ForcePathStyle,
		S3PublicEndpoint: cfg.S3.PublicEndpoint,
	})
}

// pushSender is who carries notifications to drivers' phones; nil when no
// one does.
func pushSender(cfg config.Push, out *console.Console) push.Sender {
	switch cfg.Provider {
	case "expo":
		return push.NewExpo(cfg.ExpoURL, cfg.ExpoAccessToken)
	case config.Mock:
		return push.NewMock(out)
	}
	return nil
}

// paymentProviders are the mobile-money methods offered. The stand-ins are
// a telebirr whose checkout is a page on this server, and the real CBE Birr
// adapter, which only answers calls, called by a page playing CBE Birr.
func paymentProviders(cfg *config.Config) ([]payments.Provider, error) {
	account := cfg.Payments.CBEBirr
	cbe := payments.CBEBirrConfig{
		MerchantID: account.MerchantID, Username: account.CallbackUsername, Password: account.CallbackPassword,
	}
	switch cfg.Payments.Provider {
	case config.None:
		return nil, nil
	case config.Mock:
		checkout := func(reference string) string { return cfg.PublicURL + "/dev/payments/" + reference }
		cbe.StandIn = true
		standIn, err := payments.NewCBEBirr(cbe)
		if err != nil {
			return nil, fmt.Errorf("cbebirr: %w", err)
		}
		return []payments.Provider{payments.NewMock("telebirr", "telebirr", cfg.Secret, checkout), standIn}, nil
	}
	var out []payments.Provider
	for _, code := range cfg.Payments.Providers() {
		var p payments.Provider
		var err error
		switch code {
		case "telebirr":
			p, err = telebirr(cfg.Payments.Telebirr)
		case "cbebirr":
			p, err = payments.NewCBEBirr(cbe)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", code, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func telebirr(t config.Telebirr) (*payments.Telebirr, error) {
	key, err := os.ReadFile(t.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("TELEBIRR_PRIVATE_KEY_FILE: %w", err)
	}
	pub, err := os.ReadFile(t.PublicKeyFile)
	if err != nil {
		return nil, fmt.Errorf("TELEBIRR_PUBLIC_KEY_FILE: %w", err)
	}
	return payments.NewTelebirr(payments.TelebirrConfig{
		APIURL: t.APIURL, CheckoutURL: t.CheckoutURL, FabricAppID: t.FabricAppID, AppSecret: t.AppSecret,
		MerchantAppID: t.MerchantAppID, MerchantCode: t.MerchantCode, PrivateKey: key, PublicKey: pub,
	})
}

// smsSender adapts the provider package to the service's outbox.
type smsSender struct{ p sms.SMSProvider }

func (s smsSender) Name() string { return s.p.Name() }

func (s smsSender) Send(ctx context.Context, to, body string) (string, error) {
	ctx, span := tracing.Start(ctx, "send a text")
	id, err := s.p.Send(ctx, to, body, sms.MessageTypeNotification)
	tracing.End(span, err)
	if errors.Is(err, sms.ErrRejected) {
		err = fmt.Errorf("%w: %w", service.ErrSMSRejected, err)
	}
	return id, err
}

// mailSender adapts the mail package to the service's outbox.
type mailSender struct{ s mail.Sender }

func (m mailSender) Name() string { return m.s.Name() }

func (m mailSender) Send(ctx context.Context, to, subject, body string) error {
	ctx, span := tracing.Start(ctx, "send an email")
	err := m.s.Send(ctx, mail.Message{To: to, Subject: subject, Text: body})
	tracing.End(span, err)
	return err
}
