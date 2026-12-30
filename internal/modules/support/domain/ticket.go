// Package domain is the support module's rules: what a question may say, whose turn it is to
// answer, and what each side is told by email.
package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Status is whose turn it is.
type Status string

// A ticket's statuses, and the tab of the operator's inbox that has every one of them.
const (
	Open     Status = "open"     // it waits for Kiflet
	Answered Status = "answered" // it waits for the company
	Closed   Status = "closed"
	All      Status = "all"
)

var (
	// Statuses are every one there is.
	Statuses = []Status{Open, Answered, Closed}
	// Tabs are those of the operator's inbox.
	Tabs = []Status{Open, Answered, Closed, All}
)

// After is how a message leaves a ticket, a closed one too: waiting for the other side.
func After(fromOperator bool) Status {
	if fromOperator {
		return Answered
	}
	return Open
}

// Ticket is one conversation.
type Ticket struct {
	ID        uuid.UUID
	TenantID  uuid.UUID
	Company   string
	Number    int64
	Subject   string
	Status    Status
	CreatedAt time.Time
	// OpenedBy is who asked; no one once they have gone.
	OpenedBy Person
}

// Person is someone to answer.
type Person struct{ Name, Email string }

// Message is what one side wrote.
type Message struct {
	Author       string
	FromOperator bool
	Body         string
	At           time.Time
}

// Listed is a ticket in a list.
type Listed struct {
	Ticket

	Messages  int
	UpdatedAt time.Time
}

// Question is what someone asks, as it is kept. Every field at fault is said at once.
func Question(subject, body string) (askedSubject, askedBody string, err error) {
	const longest = 200
	subject = strings.TrimSpace(subject)
	var bad apperror.Problems
	switch {
	case subject == "":
		bad.Add("subject", "Say in a few words what it's about.")
	case utf8.RuneCountInString(subject) > longest:
		bad.Add("subject", "Keep the subject under 200 characters.")
	}
	body, err = Body(body)
	if err != nil {
		bad.AddErr(err)
	}
	return subject, body, bad.Err()
}

// Body is what someone wrote, as it is kept.
func Body(written string) (string, error) {
	const longest = 5000
	body := strings.TrimSpace(written)
	switch {
	case body == "":
		return "", apperror.Invalid("body", "Write your message.")
	case utf8.RuneCountInString(body) > longest:
		return "", apperror.Invalid("body", "Keep the message under 5,000 characters.")
	}
	return body, nil
}
