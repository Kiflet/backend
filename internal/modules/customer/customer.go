// Package customer is the customer module (docs/architecture.md, section 4): what
// the people a load is for see and do without an account. They follow it by its
// tracking number, find their loads by phone, and say how it arrived. It owns no
// table: what they say is part of the shipment, and goes in its history.
//
// Three things let someone in, each to its own part: a tracking number, to a load's
// progress; a code texted to a phone, to the loads of that number; and the link
// texted with a delivery, to that delivery and its proof.
//
// No other module needs anything of it, so there is nothing in this package. The use
// cases are in app, the rules in domain and the API's operations in http.
package customer
