package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/domain"
	"github.com/kiflet/backend/internal/modules/tenancy/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// addressTries is how many addresses are tried for a company whose name others
// have too.
const addressTries = 6

// Create makes a company, with an address (its slug) of its own, in the
// transaction of its sign-up.
func (c *Companies) Create(
	ctx context.Context, conn database.Conn, n tenancy.NewCompany,
) (tenancy.Company, error) {
	address := domain.Slug(n.Name)
	for range addressTries {
		row, err := store.New(conn).CreateTenant(ctx, store.CreateTenantParams{
			Name:         n.Name,
			Slug:         address,
			Plan:         n.Plan,
			MaxDrivers:   n.MaxDrivers,
			ContactPhone: database.OrNull(n.ContactPhone),
			ContactEmail: database.OrNull(n.ContactEmail),
			RegionCity:   n.City,
			TrialEndsAt:  database.OrNull(n.TrialEndsAt),
		})
		if errors.Is(err, pgx.ErrNoRows) { // the address is taken
			address = domain.Slug(n.Name) + "-" + digits(addressDigits)
			continue
		}
		if err != nil {
			return tenancy.Company{}, fmt.Errorf("create a company: %w", err)
		}
		return companyOf(row), nil
	}
	return tenancy.Company{}, errNoAddress
}

// addressDigits are added to an address that is taken.
const addressDigits = 4

var errNoAddress = errors.New("create a company: every address tried is taken")

// digits are n decimal digits drawn at random.
func digits(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = '0' + b[i]%10
	}
	return string(b)
}
