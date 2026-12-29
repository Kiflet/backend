package domain

import "strings"

// TeamGroup is where someone in the office is on the team's page. Each is in
// one group.
type TeamGroup string

// The groups of the team's page.
const (
	TeamMember TeamGroup = "member"
	// TeamWaiting is someone who was given a password and hasn't signed in.
	TeamWaiting TeamGroup = "waiting"
	// TeamFormer is someone whose account was deactivated.
	TeamFormer TeamGroup = "former"
)

// GroupMember is the group of someone in the office.
func GroupMember(active, mustChoosePassword, hasSignedIn bool) TeamGroup {
	switch {
	case !active:
		return TeamFormer
	case mustChoosePassword && !hasSignedIn:
		return TeamWaiting
	default:
		return TeamMember
	}
}

// Matches says whether what someone searches for is in a person's name, email
// address or phone number.
func (c Contact) Matches(search string) bool {
	text := c.Name
	for _, more := range []*string{c.Email, c.Phone} {
		text += " "
		if more != nil {
			text += *more
		}
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(strings.TrimSpace(search)))
}
