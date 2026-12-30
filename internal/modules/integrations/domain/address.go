package domain

import (
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// longestURL is how long a webhook's address may be, in bytes.
const longestURL = 500

// notPublic are ranges that Go calls neither private nor loopback, and that aren't on the
// public internet either.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carriers' own
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64, which could reach any of the above
	netip.MustParsePrefix("2001:db8::/32"),
}

// notPublicNames end the names of what is on a network of one's own.
var notPublicNames = []string{".localhost", ".local", ".internal"}

// IsPublic says whether an address is on the public internet.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	return !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// CheckURL is the address that someone gives for a webhook, as it is kept. Unless
// anywhere is true, as it is in development, it must be encrypted and on the public
// internet. Where its name leads is checked again as each message goes out.
func CheckURL(given string, anywhere bool) (string, error) {
	given = strings.TrimSpace(given)
	u, err := url.Parse(given)
	if err != nil || u.Host == "" || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") ||
		len(given) > longestURL {
		return "", badURL("Enter the full address, starting with https://.")
	}
	if u.User != nil {
		return "", badURL("Leave the user name and password out of the address: check the signature instead.")
	}
	if !anywhere && u.Scheme != "https" {
		return "", badURL("The address must start with https://, so that what is sent can't be read on the way.")
	}
	if !anywhere && !mayBePublic(strings.ToLower(u.Hostname())) {
		return "", badURL("The address must be on the public internet.")
	}
	u.Fragment = ""
	return u.String(), nil
}

func badURL(message string) error { return apperror.Invalid("url", message) }

// mayBePublic says whether a host could be on the public internet, by its address or its
// name.
func mayBePublic(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return IsPublic(ip)
	}
	return strings.Contains(host, ".") &&
		!slices.ContainsFunc(notPublicNames, func(end string) bool { return strings.HasSuffix(host, end) })
}
