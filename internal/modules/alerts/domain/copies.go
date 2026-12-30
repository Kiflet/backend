package domain

import (
	"slices"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

const (
	// subjectLength and textLength are how much of an alert's message its email's subject
	// and its text have.
	subjectLength = 80
	textLength    = 220
)

// How much of the alerts a person gets a copy of, by email or by SMS.
const (
	All      = "all"
	Problems = "problems"
	None     = "none"
	// Own is the person's own choice of types, made on their account page, which is
	// none of the others.
	Own = "own"
)

// Choices are what an administrator may choose for a person.
var Choices = []string{All, Problems, None}

// ChoiceOf is the one that these types are.
func ChoiceOf(types []string) string {
	switch {
	case len(types) == 0:
		return None
	case same(types, Types):
		return All
	case same(types, problems):
		return Problems
	}
	return Own
}

// same says whether two lists without repeats have the same codes, in any order.
func same(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(b, func(code string) bool { return !slices.Contains(a, code) })
}

// TypesOf are the types of a choice, for a person who gets own now. An empty choice
// leaves them as they are.
func TypesOf(choice string, own []string) ([]string, error) {
	switch choice {
	case All:
		return Types, nil
	case Problems:
		return problems, nil
	case None:
		return []string{}, nil
	case Own, "":
		return own, nil
	}
	return nil, apperror.Invalid("channel", "Choose how each person gets alerts.")
}

// Known are the types among codes that there are, in the order of Types.
func Known(codes []string) []string {
	known := []string{}
	for _, t := range Types {
		if slices.Contains(codes, t) {
			known = append(known, t)
		}
	}
	return known
}

// Recipient is one of the office, and what they get copies of.
type Recipient struct {
	ID    uuid.UUID
	Name  string
	Role  string
	Email string // a choice
	Texts string // a choice
	// EmailConfirmed and HasPhone say whether any copy can reach them.
	EmailConfirmed bool
	HasPhone       bool
}

// RecipientChange is what one of them is to get.
type RecipientChange struct {
	ID    uuid.UUID
	Email string
	Texts string
}

// Email is the copy of an alert that is emailed. product is what the app is called, and
// site its address.
func (a Alert) Email(product, site string) (subject string, paragraphs []string) {
	return Title(a.Type) + ": " + text.Cut(a.Message, subjectLength), []string{
		a.Message,
		"Open it in " + product + ": " + site + a.Page(),
		"You get this because you chose to have these alerts emailed. Change that under Account in " + product + ".",
	}
}

// Text is the copy that is texted.
func (a Alert) Text(site string) string {
	body := Title(a.Type) + ": " + text.Cut(a.Message, textLength)
	if a.ShipmentID != uuid.Nil {
		body += " " + site + a.Page()
	}
	return body
}
