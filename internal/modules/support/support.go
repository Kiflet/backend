// Package support is the support module (docs/architecture.md, section 4): the questions that
// companies ask Kiflet, and Kiflet's answers (FR-049 AC-049.5). It owns support_tickets and
// support_messages.
//
// The rules are in domain, the use cases in app and the API's operations in http; no module
// needs more of it than its use cases.
package support
