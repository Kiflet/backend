package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Roles is a set of the parts of Kiflet a process runs.
type Roles map[string]bool

// The roles a process can take.
var allRoles = []string{"web", "worker", "scheduler", "relay"}

// ParseRoles reads a comma-separated list of roles; "all" is every one.
func ParseRoles(s string) (Roles, error) {
	r := Roles{}
	for _, name := range strings.Split(s, ",") {
		name = strings.TrimSpace(name)
		switch {
		case name == "all":
			for _, n := range allRoles {
				r[n] = true
			}
		case slices.Contains(allRoles, name):
			r[name] = true
		case name != "":
			return nil, fmt.Errorf("ROLES: %q isn't one of all, %s", name, strings.Join(allRoles, ", "))
		}
	}
	if len(r) == 0 {
		return nil, errors.New("ROLES: name at least one role, or all")
	}
	return r, nil
}

// Has says whether the process runs a role. An empty set, as tests build
// it, runs them all.
func (r Roles) Has(name string) bool { return len(r) == 0 || r[name] }

// String lists the roles in their usual order.
func (r Roles) String() string {
	var out []string
	for _, n := range allRoles {
		if r.Has(n) {
			out = append(out, n)
		}
	}
	return strings.Join(out, ",")
}
