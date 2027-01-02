// Package integrations is the integrations module (docs/architecture.md, section 4): a
// company's own systems, which ask with an API key (FR-046) and are told of its loads by
// webhooks (FR-047). It owns api_keys, webhook_endpoints and webhook_deliveries.
//
// No other module asks it for anything, so there is nothing here: the rules are in domain,
// the use cases in app and the API's operations in http. What a key may ask is the
// operations of the modules that it asks, which act for its company as they do for a
// person's.
package integrations
