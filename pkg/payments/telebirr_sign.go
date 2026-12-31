package payments

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"maps"
	"slices"
	"strings"
)

const signType = "SHA256WithRSA"

// pss is the padding of telebirr's SHA256WithRSA signatures. Its production
// gateway is reported to require RSA-PSS rather than PKCS#1 v1.5.
var pss = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}

// signString is what a signature covers: every field except sign and
// sign_type, those of biz_content among them, as name=value sorted by name
// and joined with &.
func signString(fields map[string]string) string {
	var signed []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if name != "sign" && name != "sign_type" {
			signed = append(signed, name+"="+fields[name])
		}
	}
	return strings.Join(signed, "&")
}

// signFields is our signature of a message to telebirr.
func signFields(key *rsa.PrivateKey, fields map[string]string) (string, error) {
	sum := sha256.Sum256([]byte(signString(fields)))
	sig, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], pss)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// verifyFields refuses a message that telebirr didn't sign.
func verifyFields(pub *rsa.PublicKey, fields map[string]string, sig string) error {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || sig == "" {
		return ErrBadSignature
	}
	sum := sha256.Sum256([]byte(signString(fields)))
	anySalt := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthAuto, Hash: crypto.SHA256}
	if rsa.VerifyPSS(pub, crypto.SHA256, sum[:], raw, anySalt) != nil {
		return ErrBadSignature
	}
	return nil
}

// parsePrivateKey reads an RSA private key: PEM or bare base64, PKCS#8 or
// PKCS#1.
func parsePrivateKey(b []byte) (*rsa.PrivateKey, error) {
	der := keyDER(b)
	if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("not an RSA key")
	}
	if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		return k, nil
	}
	return nil, errors.New("not an RSA private key in PEM or base64")
}

// parsePublicKey reads an RSA public key: PEM or bare base64, PKIX or
// PKCS#1.
func parsePublicKey(b []byte) (*rsa.PublicKey, error) {
	der := keyDER(b)
	if k, err := x509.ParsePKIXPublicKey(der); err == nil {
		if rk, ok := k.(*rsa.PublicKey); ok {
			return rk, nil
		}
		return nil, errors.New("not an RSA key")
	}
	if k, err := x509.ParsePKCS1PublicKey(der); err == nil {
		return k, nil
	}
	return nil, errors.New("not an RSA public key in PEM or base64")
}

// keyDER is a key without what is around it; nil when it can't be read.
func keyDER(b []byte) []byte {
	if blk, _ := pem.Decode(b); blk != nil {
		return blk.Bytes
	}
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(b)), ""))
	if err != nil {
		return nil
	}
	return der
}
