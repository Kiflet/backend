// Package reports is the reports module (docs/architecture.md, section 4): how a company's
// deliveries went in a period (FR-034), the overview that the office starts from (FR-031), and
// how the system runs, for its operator (FR-049). It owns no table: it reads the others'.
//
// The rules are in domain, the use cases in app and the API's operations in http.
package reports
