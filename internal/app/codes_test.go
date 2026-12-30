package app

import (
	"slices"
	"testing"

	alertsdomain "github.com/kiflet/backend/internal/modules/alerts/domain"
	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	driversyncdomain "github.com/kiflet/backend/internal/modules/driversync/domain"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	integrationsdomain "github.com/kiflet/backend/internal/modules/integrations/domain"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	reportsdomain "github.com/kiflet/backend/internal/modules/reports/domain"
	shipdomain "github.com/kiflet/backend/internal/modules/shipments/domain"
	support "github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/platform/jobs"
	"github.com/kiflet/backend/internal/platform/text"
)

// TestEveryCodeHasWords (audit D8): every code a person reads has words for
// each audience that reads it, in English and in Amharic, in one catalogue
// (internal/platform/text). A new status, reason, alert or state fails here
// until it has them.
func TestEveryCodeHasWords(t *testing.T) {
	reasons := slices.Concat(shipdomain.DelayReasons, shipdomain.IssueReasons, shipdomain.CancelReasons, proof.LocationReasons)
	// A driver's buttons: the statuses they may move a load to, the
	// delivery, and going back on the road after a delay.
	moves := []string{}
	for _, s := range shipdomain.AllStatuses {
		for _, m := range shipdomain.DriverMoves(s) {
			if !slices.Contains(moves, m.Move) {
				moves = append(moves, m.Move)
			}
		}
	}
	officeMoves := []string{}
	for _, s := range shipdomain.AllStatuses {
		for _, m := range shipdomain.OfficeMoves(s) {
			if !slices.Contains(officeMoves, m.Move.Move) {
				officeMoves = append(officeMoves, m.Move.Move)
			}
		}
	}
	roles := []string{identitydomain.RoleDriver, identitydomain.RoleDispatcher, identitydomain.RoleFleetManager, identitydomain.RoleAdmin, identitydomain.RolePlatformAdmin}
	for _, set := range []struct {
		audience, kind string
		codes          []string
	}{
		{text.Office, text.KindStatus, shipdomain.AllStatuses},
		{text.Customer, text.KindStatus, shipdomain.AllStatuses},
		{text.Driver, text.KindStatus, shipdomain.AllStatuses},
		{text.Office, text.KindReason, reasons},
		{text.Customer, text.KindReason, slices.Concat(shipdomain.DelayReasons, shipdomain.IssueReasons)},
		{text.Driver, text.KindReason, slices.Concat(shipdomain.DelayReasons, shipdomain.IssueReasons, proof.LocationReasons)},
		{text.Office, text.KindRole, roles},
		{text.Office, text.KindAlert, alertsdomain.Types},
		{text.Office, text.KindHeld, proof.HeldCodes},
		{text.Driver, text.KindHeld, proof.HeldCodes},
		{text.Office, text.KindInvoice, billing.InvoiceStates},
		{text.Office, text.KindPayment, billing.PaymentStates},
		{text.Office, text.KindTicket, codesOf(support.Statuses)},
		{text.Office, text.KindTicketTab, codesOf(support.Tabs)},
		{text.Office, text.KindJobState, codesOf(jobs.States)},
		{text.Office, text.KindService, reportsdomain.Services},
		{text.Office, text.KindServiceState, codesOf(reportsdomain.ServiceStates)},
		{text.Office, text.KindConnection, []string{"live", "stale", "offline", "never"}},
		{text.Office, text.KindDriverGroup, append([]string{"all"}, codesOf(fleet.DriverGroups)...)},
		{text.Office, text.KindVehicleGroup, codesOf(fleet.Tabs())},
		{text.Office, text.KindVehicleType, codesOf(fleet.VehicleTypes)},
		{text.Office, text.KindPaper, []string{"licence", "insurance", "inspection"}},
		{text.Office, text.KindPaperState, codesOf([]fleet.PaperState{fleet.PaperValid, fleet.PaperDue, fleet.PaperLapsed})},
		{text.Office, text.KindRoleHelp, identitydomain.StaffRoles},
		{text.Office, text.KindShipmentTab, shipdomain.Tabs},
		{text.Office, text.KindCannotTake, []string{shipdomain.CannotTakeLicence, shipdomain.CannotTakeLimit}},
		{text.Office, text.KindMove, officeMoves},
		{text.Office, text.KindStage, shipdomain.Stages},
		{text.Office, text.KindSource, []string{identity.SourceDashboard, identity.SourceApp, identity.SourceSMS, identity.SourceSystem, identity.SourceCustomer, identity.SourceAPI}},
		{text.Office, text.KindDocument, shipdomain.DocumentKinds},
		{text.Office, text.KindBoard, shipdomain.Boards},
		{text.Office, text.KindSeverity, alertsdomain.Severities},
		{text.Office, text.KindInvoiceKind, billing.InvoiceKinds},
		{text.Office, text.KindCycle, billing.Cycles},
		{text.Office, text.KindAlertChannel, append([]string{alertsdomain.Own}, alertsdomain.Choices...)},
		{text.Office, text.KindCustomerText, codesOf(notifydomain.CustomerTexts())},
		{text.Office, text.KindWebhookEvent, append([]string{integrationsdomain.Test}, integrationsdomain.Events...)},
		{text.Office, text.KindWebhookState, codesOf(integrationsdomain.States)},
		{text.Office, text.KindSMSState, codesOf(notifydomain.States)},
		{text.Office, text.KindSMSCode, codesOf(notifydomain.ReportCodes())},
		{text.Driver, text.KindMove, moves},
		{text.Driver, text.KindRefusal, driversyncdomain.Refusals},
		{text.Driver, text.KindRemoval, driversyncdomain.Removals},
		{text.Office, text.KindPriority, shipdomain.Priorities},
	} {
		for _, code := range set.codes {
			for _, l := range text.Languages {
				if !text.HasLabel(l.Code, set.audience, set.kind, code) {
					t.Errorf("%s %s %q has no words for the %s", l.Name, set.kind, code, set.audience)
				}
			}
		}
	}
}

// codesOf are typed codes as the words are kept by.
func codesOf[T ~string](codes []T) []string {
	out := make([]string, len(codes))
	for i, c := range codes {
		out[i] = string(c)
	}
	return out
}
