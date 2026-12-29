package domain

import (
	"fmt"
	"testing"
)

func TestGroupMember(t *testing.T) {
	for _, c := range []struct {
		active, mustChoose, signedIn bool
		want                         TeamGroup
	}{
		{true, false, true, TeamMember},
		{true, false, false, TeamMember},
		{true, true, false, TeamWaiting},
		{true, true, true, TeamMember}, // given another password since
		{false, true, false, TeamFormer},
		{false, false, true, TeamFormer},
	} {
		if got := GroupMember(c.active, c.mustChoose, c.signedIn); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestMatches(t *testing.T) {
	who := Contact{Name: aName, Email: new(anEmail), Phone: new(aPhone)}
	for search, want := range map[string]bool{
		"": true, "  ": true, " selam ": true, "TADESSE": true, "example.et": true, "0911": true, "dawit": false,
	} {
		if who.Matches(search) != want {
			t.Errorf("%q: %v", search, !want)
		}
	}
	if (Contact{Name: aName}).Matches("0911") {
		t.Error("someone without a phone number was found by one")
	}
}

func TestNavigation(t *testing.T) {
	const dispatch = "{dispatch [overview shipments drivers vehicles alerts reports]}"
	const help = "{help [help]}"
	for role, want := range map[string]string{
		RoleDispatcher:    "[" + dispatch + " " + help + "]",
		RoleFleetManager:  "[" + dispatch + " " + help + "]",
		RoleAdmin:         "[" + dispatch + " {company [team billing settings]} " + help + "]",
		RolePlatformAdmin: "[{operator [companies billing support audit health]}]",
	} {
		if got := fmt.Sprint(Navigation(role)); got != want {
			t.Errorf("%s sees %s", role, got)
		}
	}
}
