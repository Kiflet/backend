// Package domain is the data module's rules.
package domain

import (
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// Former is what someone is called once their details are removed.
func Former(driver bool) string {
	if driver {
		return "Former driver"
	}
	return "Former staff member"
}

// Confirm refuses to delete a company unless its name was typed as it is.
func Confirm(name, typed string) error {
	if strings.TrimSpace(typed) != name {
		return apperror.Invalid("confirm", "Type the company's name exactly as shown to delete it.")
	}
	return nil
}
