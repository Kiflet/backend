package domain

import (
	"fmt"
	"strings"
)

// Email is what one side is told when the other writes.
type Email struct {
	Subject    string
	Paragraphs []string
}

// Words write the emails.
type Words struct {
	// Product is what Kiflet calls itself, and Site its address.
	Product string
	Site    string
}

// Asked tells the operator what someone wrote; opened says that it is a new ticket's question.
func (w Words) Asked(t Ticket, by, body string, opened bool) Email {
	what := "replied to"
	if opened {
		what = "opened"
	}
	return Email{
		Subject: fmt.Sprintf("[#%d] %s — %s", t.Number, t.Subject, t.Company),
		Paragraphs: []string{
			fmt.Sprintf("%s of %s %s ticket #%d:", by, t.Company, what, t.Number),
			quoted(body),
			"Answer it at " + w.Site + "/app/platform/support/" + t.ID.String(),
		},
	}
}

// Answer tells the company what the operator wrote.
func (w Words) Answer(t Ticket, body string) Email {
	return Email{
		Subject: fmt.Sprintf("Re: [#%d] %s", t.Number, t.Subject),
		Paragraphs: []string{
			fmt.Sprintf("%s support answered ticket #%d:", w.Product, t.Number),
			quoted(body),
			"Reply at " + w.Site + "/app/help/" + t.ID.String(),
		},
	}
}

// quoted is a message as an email quotes it.
func quoted(body string) string { return "> " + strings.ReplaceAll(body, "\n", "\n> ") }
