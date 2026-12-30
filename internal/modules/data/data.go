// Package data is the data module (docs/architecture.md, section 4): what becomes of what a
// company keeps in Kiflet (FR-041, AC-049.3). Its administrators download all of it and remove
// the details of people who left, customers' details go once the keeping period is over, and
// the platform's operator deletes a company.
//
// It owns no table. It reads the others' for the download, and each module removes what is in
// its own.
package data
