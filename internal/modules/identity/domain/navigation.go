package domain

// Page is a page of the dashboard, as GET /me names it. The web app has one for
// each; who sees which is decided here.
type Page string

// The pages.
const (
	PageOverview  Page = "overview"
	PageShipments Page = "shipments"
	PageDrivers   Page = "drivers"
	PageVehicles  Page = "vehicles"
	PageAlerts    Page = "alerts"
	PageReports   Page = "reports"
	PageTeam      Page = "team"
	PageBilling   Page = "billing"
	PageSettings  Page = "settings"
	PageHelp      Page = "help"
	PageCompanies Page = "companies"
	PageSupport   Page = "support"
	PageAudit     Page = "audit"
	PageHealth    Page = "health"
)

// Section is a group of pages in the dashboard's navigation.
type Section struct {
	Name  string
	Pages []Page
}

// Navigation is the pages someone in the office sees by their role, in order.
func Navigation(role string) []Section {
	if role == RolePlatformAdmin {
		return []Section{{"operator", []Page{PageCompanies, PageBilling, PageSupport, PageAudit, PageHealth}}}
	}
	sections := []Section{
		{"dispatch", []Page{PageOverview, PageShipments, PageDrivers, PageVehicles, PageAlerts, PageReports}},
	}
	if CanManageCompany(role) {
		sections = append(sections, Section{"company", []Page{PageTeam, PageBilling, PageSettings}})
	}
	return append(sections, Section{"help", []Page{PageHelp}})
}
