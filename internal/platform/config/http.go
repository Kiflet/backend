package config

// HTTP is how the app answers requests.
type HTTP struct {
	Port string
	// TrustProxy takes the client address from the last X-Forwarded-For
	// entry, the one the proxy adds. Enable only behind a reverse proxy
	// that sets it.
	TrustProxy bool
	// DevReload re-reads the driver PWA's files from disk on every request.
	DevReload bool
	// DriverAPIPerAddress is how many requests a minute the driver app's
	// API takes from one address. Each driver has an allowance of their
	// own; this only bounds what one address can send with tokens that
	// aren't good, and is set high because Ethio telecom puts many phones
	// behind one address. 0 means no limit, for a load test from one
	// machine.
	DriverAPIPerAddress int
}

func loadHTTP(c *Config) (err error) {
	c.HTTP = HTTP{Port: text("PORT", "8080")}
	if c.HTTP.TrustProxy, err = yes("TRUST_PROXY", false); err != nil {
		return err
	}
	if c.HTTP.DevReload, err = yes("DEV_RELOAD", false); err != nil {
		return err
	}
	c.HTTP.DriverAPIPerAddress, err = number("DRIVER_API_PER_ADDRESS", 12000, atLeast(0),
		"a number of requests a minute, or 0 for no limit")
	return err
}
