package domain

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestQuestion(t *testing.T) {
	const (
		noSubject, longSubject = "Say in a few words what it's about.", "Keep the subject under 200 characters."
		noBody, longBody       = "Write your message.", "Keep the message under 5,000 characters."
	)
	for name, c := range map[string]struct {
		subject, body string
		refused       map[string]string // by the field
	}{
		"as it was written": {subject: "Plates", body: "How do I change one?"},
		"with space around": {subject: " Plates\t", body: "\nHow do I change one? "},
		"as long as may be": {subject: strings.Repeat("ሀ", 200), body: strings.Repeat("ሀ", 5000)},
		"nothing at all":    {subject: " ", body: "\n", refused: map[string]string{"subject": noSubject, "body": noBody}},
		"no subject":        {body: "How?", refused: map[string]string{"subject": noSubject}},
		"no message":        {subject: "Plates", refused: map[string]string{"body": noBody}},
		"too long": {
			subject: strings.Repeat("ሀ", 201), body: strings.Repeat("ሀ", 5001),
			refused: map[string]string{"subject": longSubject, "body": longBody},
		},
	} {
		subject, body, err := Question(c.subject, c.body)
		if c.refused == nil {
			if err != nil || subject != strings.TrimSpace(c.subject) || body != strings.TrimSpace(c.body) {
				t.Errorf("%s: %q, %q, %v", name, subject, body, err)
			}
			continue
		}
		if e, ok := apperror.As(err); !ok || !maps.Equal(e.FieldMessages(), c.refused) {
			t.Errorf("%s: %v, want %v", name, err, c.refused)
		}
	}
}

func TestAfter(t *testing.T) {
	if After(true) != Answered || After(false) != Open {
		t.Errorf("after the operator %s, after the company %s", After(true), After(false))
	}
}

func TestEmails(t *testing.T) {
	words := Words{Product: "Kiflet", Site: "https://kiflet.example"}
	ticket := Ticket{
		ID: uuid.MustParse("7b1c1a52-6f0e-4a35-9d0c-4c1f0f6f3f11"), Number: 1007, Subject: "Plates", Company: "Abay Freight",
	}
	for name, c := range map[string]struct {
		got     Email
		subject string
		said    []string
	}{
		"a question": {
			words.Asked(ticket, "Almaz", "How do I change one?\n\nIt is sold.", true), "[#1007] Plates — Abay Freight",
			[]string{
				"Almaz of Abay Freight opened ticket #1007:", "> How do I change one?\n> \n> It is sold.",
				"Answer it at https://kiflet.example/app/platform/support/7b1c1a52-6f0e-4a35-9d0c-4c1f0f6f3f11",
			},
		},
		"more of it": {
			words.Asked(ticket, "Almaz", "And its colour?", false), "[#1007] Plates — Abay Freight",
			[]string{
				"Almaz of Abay Freight replied to ticket #1007:", "> And its colour?",
				"Answer it at https://kiflet.example/app/platform/support/7b1c1a52-6f0e-4a35-9d0c-4c1f0f6f3f11",
			},
		},
		"an answer": {
			words.Answer(ticket, "On the truck's page."), "Re: [#1007] Plates",
			[]string{
				"Kiflet support answered ticket #1007:", "> On the truck's page.",
				"Reply at https://kiflet.example/app/help/7b1c1a52-6f0e-4a35-9d0c-4c1f0f6f3f11",
			},
		},
	} {
		if c.got.Subject != c.subject || !slices.Equal(c.got.Paragraphs, c.said) {
			t.Errorf("%s: %q %q, want %q %q", name, c.got.Subject, c.got.Paragraphs, c.subject, c.said)
		}
	}
}
