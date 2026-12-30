package http

import (
	"context"
	"slices"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// What the overview shows of each of its lists.
const (
	overviewLoads  = 8
	overviewLatest = 20
)

// FillOverview says how the loads stand, shows the first of one of the overview's groups of
// them, the first group unless board names another, and what last happened.
func (h *Handler) FillOverview(
	ctx context.Context, caller *identity.Principal, board string, out *api.Overview,
) error {
	if board == "" {
		board = domain.Boards[0]
	}
	if !slices.Contains(domain.Boards, board) {
		return apperror.Invalid("board", "Choose one of the board's tabs.")
	}
	counts, err := h.board.Counts(ctx, caller.TenantID)
	if err != nil {
		return err
	}
	delivered, err := h.board.DeliveredToday(ctx, caller.TenantID)
	if err != nil {
		return err
	}
	tally := tally(counts)
	out.Figures.Active, out.Figures.OnTheRoad = tally.in(domain.ActiveStatuses), tally.in(domain.OnRoadStatuses)
	out.Figures.Attention = tally.in(domain.TabStatuses("attention"))
	out.Figures.Waiting = tally.in(domain.TabStatuses("pending"))
	out.Figures.DeliveredToday = delivered
	out.Setup.Shipment = len(counts) > 0
	if out.Board, err = h.overviewBoard(ctx, caller, board, tally); err != nil {
		return err
	}
	out.Activity, err = h.latest(ctx, caller)
	return err
}

// tally is how many loads are in each status.
type tally map[string]int

func (t tally) in(statuses []string) (n int) {
	for _, s := range statuses {
		n += t[s]
	}
	return n
}

func (h *Handler) overviewBoard(
	ctx context.Context, caller *identity.Principal, code string, counts tally,
) (api.OverviewBoard, error) {
	b := domain.BoardOf(code)
	filter := app.Filter{Statuses: b.Statuses, Sort: b.Sort}
	found, total, err := h.board.List(ctx, caller.TenantID, filter, 1, overviewLoads)
	if err != nil {
		return api.OverviewBoard{}, err
	}
	seen, err := h.positions.LastPositions(ctx, caller.TenantID)
	if err != nil {
		return api.OverviewBoard{}, err
	}
	view := boardView{site: h.site, readOnly: h.readOnly(caller), now: h.now(), seen: seen}
	out := api.OverviewBoard{
		Tab: code, ListTab: b.Tab, Total: total, Tabs: make([]api.BoardTab, len(domain.Boards)),
		Shipments: view.loads(found),
	}
	for i, one := range domain.Boards {
		out.Tabs[i] = api.BoardTab{Code: one, Label: apihttp.Code(text.KindBoard, one).Label}
		if one != "delivered" { // which are many, and old
			out.Tabs[i].Count = new(counts.in(domain.BoardOf(one).Statuses))
		}
	}
	return out, nil
}

// latest is what last happened to the company's loads.
func (h *Handler) latest(ctx context.Context, caller *identity.Principal) ([]api.ActivityItem, error) {
	entries, err := h.board.Latest(ctx, caller.TenantID, overviewLatest)
	if err != nil {
		return nil, err
	}
	names, err := h.page.DriverNames(ctx, caller.TenantID)
	if err != nil {
		return nil, err
	}
	out := make([]api.ActivityItem, len(entries))
	for i, e := range entries {
		// Where it happened is the load's own page's to say.
		e.Latitude, e.Longitude = nil, nil
		out[i] = api.ActivityItem{
			Event:    timelineItem(e.Event, names),
			Shipment: api.ShipmentRef{Id: e.ShipmentID, TrackingNumber: e.TrackingNumber},
		}
	}
	return out, nil
}
