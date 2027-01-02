package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// LocalDisk keeps the files on the server's own disk (STORAGE_TYPE).
const LocalDisk = "local"

// Storage is where signatures, photos and documents are kept.
type Storage struct {
	// Type is LocalDisk, for files under Path, or s3.
	Type string
	Path string
	S3   S3
}

// S3 is a bucket: Garage's, or any store with the same API.
type S3 struct {
	Bucket    string
	Region    string
	Endpoint  string
	AccessKey string
	SecretKey string
	UseSSL    bool
	// ForcePathStyle names the bucket in the URL's path; Garage behind
	// Caddy wants it.
	ForcePathStyle bool
	// PublicEndpoint is where browsers and phones reach the store, for
	// presigned URLs, when the app reaches it at a private address. In
	// production it is files.<PUBLIC_URL's host> unless set, which Caddy
	// passes to Garage (deployments/Caddyfile).
	PublicEndpoint string
}

func loadStorage(c *Config) (err error) {
	c.Storage = Storage{
		Type: text("STORAGE_TYPE", LocalDisk),
		Path: text("STORAGE_PATH", "./uploads"),
		S3: S3{
			Bucket:         text("S3_BUCKET", ""),
			Region:         text("S3_REGION", "us-east-1"),
			Endpoint:       text("S3_ENDPOINT", ""),
			AccessKey:      text("S3_ACCESS_KEY", ""),
			SecretKey:      text("S3_SECRET_KEY", ""),
			PublicEndpoint: address("S3_PUBLIC_ENDPOINT"),
		},
	}
	if c.Storage.S3.UseSSL, err = yes("S3_USE_SSL", true); err != nil {
		return err
	}
	if c.Storage.S3.ForcePathStyle, err = yes("S3_FORCE_PATH_STYLE", false); err != nil {
		return err
	}
	if c.IsProduction() && c.Storage.Type == "s3" {
		return c.Storage.S3.publish(c.PublicURL)
	}
	return nil
}

// publish makes sure phones can reach the store their uploads are signed
// for: a name only the server's own network knows, such as
// http://garage:3900, would fail on every phone, and only there.
func (s *S3) publish(publicURL string) error {
	if s.PublicEndpoint == "" && privateEndpoint(s.Endpoint) {
		s.PublicEndpoint = "https://files." + strings.TrimPrefix(publicURL, "https://")
	}
	if e := s.PublicEndpoint; e != "" && (!strings.HasPrefix(e, "https://") || privateEndpoint(e)) {
		return fmt.Errorf("S3_PUBLIC_ENDPOINT must be an https:// address phones can reach, not %q", e)
	}
	return nil
}

// privateEndpoint says whether an S3 endpoint is one only the server's own
// network reaches: a bare name, as Compose gives a service, or a private or
// loopback address. No endpoint is AWS's own.
func privateEndpoint(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local")
}
