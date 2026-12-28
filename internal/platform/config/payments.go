package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Payments is how companies pay for their plan.
type Payments struct {
	// Provider is mock (telebirr and CBE Birr stand-ins played by pages on
	// this server), none (bank transfer only), or the providers offered,
	// comma-separated: telebirr, cbebirr. It defaults to none in production.
	Provider string
	Telebirr Telebirr
	CBEBirr  CBEBirr
	// BankDetails tells companies where to send a bank transfer, which the
	// platform operator then records by hand. Empty: transfers aren't
	// offered.
	BankDetails string
}

// Telebirr is a telebirr merchant's account (H5 C2B web checkout). The keys
// are files: the merchant's private key, and telebirr's public key that
// checks its notifications.
type Telebirr struct {
	APIURL         string
	CheckoutURL    string
	FabricAppID    string
	AppSecret      string
	MerchantAppID  string
	MerchantCode   string
	PrivateKeyFile string
	PublicKeyFile  string
}

// CBEBirr is a CBE Birr merchant's account: the ID payers pay to, and the
// login CBE Birr's servers use when they call Kiflet about a payment.
type CBEBirr struct {
	MerchantID       string
	CallbackUsername string
	CallbackPassword string
}

func loadPayments(c *Config) error {
	p := &c.Payments
	*p = Payments{
		Provider: strings.ReplaceAll(strings.ToLower(text("PAYMENT_PROVIDER", c.mockOrNone())), " ", ""),
		Telebirr: Telebirr{
			APIURL:         text("TELEBIRR_API_URL", ""),
			CheckoutURL:    text("TELEBIRR_CHECKOUT_URL", ""),
			FabricAppID:    text("TELEBIRR_FABRIC_APP_ID", ""),
			AppSecret:      text("TELEBIRR_APP_SECRET", ""),
			MerchantAppID:  text("TELEBIRR_MERCHANT_APP_ID", ""),
			MerchantCode:   text("TELEBIRR_MERCHANT_CODE", ""),
			PrivateKeyFile: text("TELEBIRR_PRIVATE_KEY_FILE", ""),
			PublicKeyFile:  text("TELEBIRR_PUBLIC_KEY_FILE", ""),
		},
		CBEBirr: CBEBirr{
			MerchantID:       text("CBEBIRR_MERCHANT_ID", ""),
			CallbackUsername: text("CBEBIRR_CALLBACK_USERNAME", ""),
			CallbackPassword: text("CBEBIRR_CALLBACK_PASSWORD", ""),
		},
		BankDetails: text("BILLING_BANK_DETAILS", ""),
	}
	if p.BankDetails == "" && !c.IsProduction() {
		p.BankDetails = "Commercial Bank of Ethiopia, account 1000000000000, " + c.AppName +
			" (example details: set BILLING_BANK_DETAILS)"
	}
	if p.Provider == Mock {
		p.CBEBirr.standIn(c.Secret)
	}
	if p.Provider == None && p.BankDetails == "" {
		return errors.New("BILLING_BANK_DETAILS must be set in production: " +
			"without a payment provider, a bank transfer is the only way companies can pay")
	}
	return p.check()
}

// Providers are the providers PAYMENT_PROVIDER lists, none for mock or none.
func (p Payments) Providers() []string {
	if p.Provider == Mock || p.Provider == None {
		return nil
	}
	return strings.Split(p.Provider, ",")
}

// check refuses a provider it doesn't know, or one whose settings are
// missing, naming them.
func (p Payments) check() error {
	seen := map[string]bool{}
	for _, code := range p.Providers() {
		var missing []string
		switch code {
		case "telebirr":
			missing = p.Telebirr.missing()
		case "cbebirr":
			missing = p.CBEBirr.missing()
		default:
			return fmt.Errorf("PAYMENT_PROVIDER %q: want mock, none, or telebirr and cbebirr separated by commas",
				p.Provider)
		}
		if seen[code] {
			return fmt.Errorf("PAYMENT_PROVIDER lists %s twice", code)
		}
		seen[code] = true
		if len(missing) > 0 {
			return fmt.Errorf("PAYMENT_PROVIDER offers %s, which needs %s", code, strings.Join(missing, ", "))
		}
	}
	return nil
}

func (t Telebirr) missing() []string {
	return unset(
		"TELEBIRR_API_URL", t.APIURL, "TELEBIRR_CHECKOUT_URL", t.CheckoutURL,
		"TELEBIRR_FABRIC_APP_ID", t.FabricAppID, "TELEBIRR_APP_SECRET", t.AppSecret,
		"TELEBIRR_MERCHANT_APP_ID", t.MerchantAppID, "TELEBIRR_MERCHANT_CODE", t.MerchantCode,
		"TELEBIRR_PRIVATE_KEY_FILE", t.PrivateKeyFile, "TELEBIRR_PUBLIC_KEY_FILE", t.PublicKeyFile)
}

func (b CBEBirr) missing() []string {
	return unset("CBEBIRR_MERCHANT_ID", b.MerchantID,
		"CBEBIRR_CALLBACK_USERNAME", b.CallbackUsername, "CBEBIRR_CALLBACK_PASSWORD", b.CallbackPassword)
}

// unset names the settings among name, value pairs that are empty.
func unset(pairs ...string) []string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if strings.TrimSpace(pairs[i+1]) == "" {
			out = append(out, pairs[i])
		}
	}
	return out
}

// standIn fills in what the stand-in CBE Birr needs. It is the real adapter,
// called by the page that plays CBE Birr's servers, so it needs a merchant ID
// and a login: the login is derived from the secret, so it is the
// deployment's own.
func (b *CBEBirr) standIn(secret []byte) {
	if b.MerchantID == "" {
		b.MerchantID = "100100"
	}
	if b.CallbackUsername == "" {
		b.CallbackUsername = "cbebirr"
	}
	if b.CallbackPassword == "" {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte("cbebirr stand-in callbacks"))
		b.CallbackPassword = hex.EncodeToString(mac.Sum(nil))[:32]
	}
}
