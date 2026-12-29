package domain

import (
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/phone"
)

// maxName is the length of the longest name kept, of a person or a company.
const maxName = 120

// Contact is what someone is called and how they are reached.
type Contact struct {
	Name string
	// Phone and Email are nil for someone who has none. Each is one person's
	// among every company's.
	Phone *string
	Email *string
}

// SignInAs is what someone in the office types to sign in: their email address,
// or their phone number if they have none.
func (c Contact) SignInAs() string {
	for _, typed := range []*string{c.Email, c.Phone} {
		if typed != nil {
			return *typed
		}
	}
	return ""
}

// Details are what a form says of someone, as it was typed.
type Details struct {
	Name  string
	Phone string
	Email string
	// Role is for the office's staff; a driver has no other.
	Role string
}

// CheckDriver tidies a driver's details, or says what is wrong with each. They
// sign in with their phone number.
func (d Details) CheckDriver() (Contact, error) {
	var bad apperror.Problems
	c := d.check(&bad, true)
	return c, bad.Err()
}

// CheckStaff tidies the details of someone in the office, who signs in with an
// email address or a phone number. Their role is one to choose, or the one
// they have, which is empty for someone new: the operator's isn't one to choose.
func (d Details) CheckStaff(has string) (Contact, error) {
	var bad apperror.Problems
	c := d.check(&bad, false)
	if strings.TrimSpace(d.Email) == "" && strings.TrimSpace(d.Phone) == "" {
		bad.Add("email", "Enter an email address or phone number to sign in with.")
	}
	if d.Role == "" || d.Role != has && !slices.Contains(StaffRoles, d.Role) {
		bad.Add("role", "Choose a role.")
	}
	return c, bad.Err()
}

func (d Details) check(bad *apperror.Problems, phoneNeeded bool) Contact {
	c := Contact{Name: strings.Join(strings.Fields(d.Name), " ")}
	switch {
	case c.Name == "":
		bad.Add("full_name", "Enter the full name.")
	case utf8.RuneCountInString(c.Name) > maxName:
		bad.Add("full_name", "That name is too long.")
	}
	if phoneNeeded || strings.TrimSpace(d.Phone) != "" {
		if number, err := phone.Normalize(d.Phone); err != nil {
			bad.Add("phone", err.Error())
		} else {
			c.Phone = &number
		}
	}
	if email := strings.TrimSpace(d.Email); email != "" {
		if !isEmail(email) {
			bad.Add("email", "Enter a valid email address.")
		} else {
			c.Email = new(strings.ToLower(email))
		}
	}
	return c
}

// isEmail says whether s is an address and nothing more: "Almaz <a@b.et>"
// isn't.
func isEmail(s string) bool {
	parsed, err := mail.ParseAddress(s)
	return err == nil && parsed.Address == s && strings.Contains(s, ".")
}
