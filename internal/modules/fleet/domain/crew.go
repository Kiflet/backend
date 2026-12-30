package domain

import (
	"slices"
	"time"
)

// Crew are a company's active drivers, and who of them can take a load.
type Crew struct {
	Active int
	OnDuty int
	// Free are those on duty who have no load, and whose licence holds: who was heard from
	// last is first.
	Free []ListedDriver
}

// CrewOf counts them. today is the time where the company is.
func CrewOf(drivers []ListedDriver, today time.Time) Crew {
	var c Crew
	for _, d := range drivers {
		if d.Active {
			c.Active++
		}
		if !d.OnDuty {
			continue
		}
		c.OnDuty++
		if d.Loads == 0 && StateOn(d.LicenceUntil, today) != PaperLapsed {
			c.Free = append(c.Free, d)
		}
	}
	slices.SortStableFunc(c.Free, func(a, b ListedDriver) int { return b.heardFrom().Compare(a.heardFrom()) })
	return c
}

// heardFrom is when the driver's app last said something; zero for never.
func (d ListedDriver) heardFrom() time.Time {
	if d.App == nil {
		return time.Time{}
	}
	return d.App.LastSyncAt
}
