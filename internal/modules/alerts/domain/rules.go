package domain

import "github.com/kiflet/backend/internal/platform/apperror"

// Rules are what a company is alerted about on the road, and when. The log of changes
// keeps them by these names.
type Rules struct {
	ProblemsOn     bool
	LateOn         bool
	LateMinutes    int
	OfflineOn      bool
	OfflineMinutes int
	StopOn         bool
	StopMinutes    int
	RouteOn        bool
	RouteKm        int
}

// DefaultRules are those of a company that never changed them. The columns' defaults
// (migrations) are the same.
var DefaultRules = Rules{
	ProblemsOn: true, LateOn: true, LateMinutes: 0, OfflineOn: true, OfflineMinutes: 240,
	StopOn: true, StopMinutes: 45, RouteOn: true, RouteKm: 20,
}

// Limit is what a rule may be set to.
type Limit struct {
	Field    string
	Min, Max int
	refusal  string
}

// Limits keep each alert useful: a minute late is noise, a day late is news.
var Limits = []Limit{
	{"late_minutes", 0, 1440, "Running late takes 0 to 1,440 minutes."},
	{"offline_minutes", 15, 1440, "Phone offline takes 15 to 1,440 minutes."},
	{"stop_minutes", 10, 720, "A long stop takes 10 to 720 minutes."},
	{"route_km", 2, 200, "Off the route takes 2 to 200 km."},
}

// Check refuses rules outside Limits.
func (r Rules) Check() error {
	set := map[string]int{
		"late_minutes": r.LateMinutes, "offline_minutes": r.OfflineMinutes,
		"stop_minutes": r.StopMinutes, "route_km": r.RouteKm,
	}
	for _, l := range Limits {
		if v := set[l.Field]; v < l.Min || v > l.Max {
			return apperror.Invalid(l.Field, l.refusal)
		}
	}
	return nil
}

// Ruled says whether a rule decides if an alert of a type is raised. What the timed
// checks look for follows its own rules in their queries; this is what a driver reports.
func Ruled(kind string) bool { return kind == IssueReported || kind == DelayReported }

// Allow says whether an alert of a type is raised.
func (r Rules) Allow(kind string) bool { return r.ProblemsOn || !Ruled(kind) }
