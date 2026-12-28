package config

// Monitoring is what the app says about itself.
type Monitoring struct {
	LogLevel string
	// TracesTo is the OpenTelemetry collector's address
	// (OTEL_EXPORTER_OTLP_ENDPOINT, http://collector:4318). Empty, nothing is
	// traced.
	TracesTo string
	// MetricsToken, when set, enables /metrics for requests bearing it.
	MetricsToken string
}

func loadMonitoring(c *Config) error {
	c.Monitoring = Monitoring{
		LogLevel:     text("LOG_LEVEL", "info"),
		TracesTo:     address("OTEL_EXPORTER_OTLP_ENDPOINT"),
		MetricsToken: text("METRICS_TOKEN", ""),
	}
	return nil
}
