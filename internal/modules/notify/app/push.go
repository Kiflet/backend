// Package app is the notify module's implementation.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/push"
)

const (
	// tooLate is how old an event may be and still be news: after RabbitMQ
	// or Expo was away for longer, the phones have synced since.
	tooLate = time.Hour
	// keepTrying is how long Google and Apple hold a push for a phone that
	// is off, such as overnight.
	keepTrying = 24 * time.Hour
	// receiptsAfter is how long Expo says to wait before asking what became
	// of a push.
	receiptsAfter = 15 * time.Minute
)

// Sessions says whether a sign-in still holds: identity.Sessions.
type Sessions interface {
	Active(ctx context.Context, id pgtype.UUID) (bool, error)
}

// Users finds a driver: identity.Users.
type Users interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id pgtype.UUID) (identity.User, error)
}

// Loads finds a load: shipments.Shipments.
type Loads interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id pgtype.UUID) (shipments.Shipment, error)
}

// Deps are what the pushes need of the rest.
type Deps struct {
	Pool     *database.Pool
	Sender   push.Sender // nil sends none; the phones are still registered
	Sessions Sessions
	Users    Users
	Loads    Loads
	Location *time.Location // the zone times are told in
	Log      *slog.Logger
	Now      func() time.Time // nil is the clock
}

// Pushes is notify.Pushes.
type Pushes struct {
	Deps
	q *store.Queries
}

var _ notify.Pushes = (*Pushes)(nil)

// NewPushes is the module's pushes to drivers' phones.
func NewPushes(d Deps) *Pushes {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	return &Pushes{Deps: d, q: store.New(d.Pool)}
}

func (s *Pushes) Register(ctx context.Context, p notify.Phone) error {
	if !push.Valid(p.Token) {
		return apperror.Invalid("token", "That isn't an Expo push token.")
	}
	if p.Platform != driversync.PlatformAndroid && p.Platform != driversync.PlatformIOS {
		return apperror.Invalid("platform", "The platform is android or ios.")
	}
	if len(p.DeviceID) > 100 {
		return apperror.Invalid("device_id", "A device's ID is at most 100 characters.")
	}
	// The phone may have been another company's driver's until now.
	return s.q.RegisterToken(database.ForEveryCompany(ctx), store.RegisterTokenParams{
		Token: p.Token, TenantID: p.TenantID, DriverID: p.DriverID, SessionID: p.SessionID, DeviceID: p.DeviceID, Platform: p.Platform,
	})
}

func (s *Pushes) Forget(ctx context.Context, conn database.Conn, tenantID, driverID pgtype.UUID) error {
	return store.New(conn).ForgetTokens(ctx, store.ForgetTokensParams{DriverID: driverID, TenantID: tenantID})
}

// Notice is a push to a driver, before it is known on which phones and in
// which language.
type Notice struct {
	DriverID string
	Kind     string // notify.PushAssigned…
	Reason   string // for PushCancelled: driversync's Cancelled, Reassigned or Unassigned
	LoadID   string // empty for a message to every driver
	Number   string // the load's tracking number
	Moved    bool   // for PushChanged: where the load goes has changed
	About    string // what it is about, for Tag: a load or a broadcast
}

// For are the notices an event means: what the office did to a driver's
// work. What the driver did themselves is no news to them.
func For(e notify.Event) ([]Notice, error) {
	if e.Type == notify.BroadcastSent {
		var b notify.Broadcast
		if err := json.Unmarshal(e.Payload, &b); err != nil {
			return nil, err
		}
		out := make([]Notice, 0, len(b.DriverIDs))
		for _, d := range b.DriverIDs {
			out = append(out, Notice{DriverID: d, Kind: notify.PushMessage, About: b.BroadcastID})
		}
		return out, nil
	}
	if !strings.HasPrefix(e.Type, "shipment.") {
		return nil, nil
	}
	var c shipments.Changed
	if err := json.Unmarshal(e.Payload, &c); err != nil {
		return nil, err
	}
	notice := func(driver, kind string) Notice {
		return Notice{DriverID: driver, Kind: kind, LoadID: c.ShipmentID, Number: c.TrackingNumber, About: c.ShipmentID}
	}
	var out []Notice
	// Whoever had it before; not of a cancelled load, which they were told
	// of when it was cancelled.
	if prev := c.PreviousDriverID; prev != "" && prev != c.LoadDriverID && c.FromStatus != "cancelled" {
		n := notice(prev, notify.PushCancelled)
		n.Reason = driversync.RemovalReason(c.Status, c.LoadDriverID != "")
		out = append(out, n)
	}
	driver := c.LoadDriverID
	if driver == "" || driver == c.ActorID {
		return out, nil
	}
	switch c.Type {
	case "assigned":
		switch {
		case c.Status == "delivered" || c.Status == "cancelled":
			// A proof accepted from the driver who delivered it.
		case c.NewDriver:
			out = append(out, notice(driver, notify.PushAssigned))
		default:
			out = append(out, notice(driver, notify.PushChanged))
		}
	case "status_changed":
		n := notice(driver, notify.PushChanged)
		switch {
		case c.ToStatus == "cancelled":
			n.Kind, n.Reason = notify.PushCancelled, driversync.Cancelled
		case c.FromStatus == "cancelled":
			n.Kind = notify.PushAssigned
		}
		out = append(out, n)
	case "edited":
		if c.VisibleToDriver {
			n := notice(driver, notify.PushChanged)
			n.Moved = slices.Contains(c.Fields, "destination")
			out = append(out, n)
		}
	case "message":
		if c.VisibleToDriver && c.DriverID == driver {
			out = append(out, notice(driver, notify.PushMessage))
		}
	}
	return out, nil
}

// outgoing is a message to one phone, and the event it came of.
type outgoing struct {
	msg   push.Message
	event int
}

func (s *Pushes) Tell(ctx context.Context, evs []notify.Event) []error {
	errs := make([]error, len(evs))
	if s.Sender == nil {
		return errs
	}
	notices := make([][]Notice, len(evs))
	drivers := map[pgtype.UUID]bool{}
	for i, e := range evs {
		if !e.OccurredAt.IsZero() && s.Now().Sub(e.OccurredAt) > tooLate {
			continue
		}
		ns, err := For(e)
		if err != nil {
			// It will read no better the next time.
			s.Log.ErrorContext(ctx, "an event no push could be made of", logger.Err(err), slog.String("type", e.Type))
			continue
		}
		notices[i] = ns
		for _, n := range ns {
			if id := parse(n.DriverID); id.Valid {
				drivers[id] = true
			}
		}
	}
	if len(drivers) == 0 {
		return errs
	}
	all := func(err error) []error {
		for i := range evs {
			if len(notices[i]) > 0 {
				errs[i] = err
			}
		}
		return errs
	}
	rows, err := s.q.TokensOf(ctx, slices.Collect(maps.Keys(drivers)))
	if err != nil {
		return all(err)
	}
	phones, err := s.signedIn(ctx, rows)
	if err != nil {
		return all(err)
	}
	var out []outgoing
	for i, e := range evs {
		for _, n := range notices[i] {
			tokens := phones[person{parse(e.TenantID), parse(n.DriverID)}]
			if len(tokens) == 0 {
				continue
			}
			msg, ok, err := s.words(ctx, parse(e.TenantID), n)
			if err != nil {
				errs[i] = err
				break
			}
			for _, token := range tokens {
				if ok {
					msg.To = token
					out = append(out, outgoing{msg, i})
				}
			}
		}
	}
	for batch := range slices.Chunk(out, push.MaxMessages) {
		if err := s.send(ctx, batch); err != nil {
			for _, o := range batch {
				errs[o.event] = err
			}
		}
	}
	return errs
}

type person struct{ tenant, driver pgtype.UUID }

// signedIn are the tokens whose sign-in still holds, by driver. The others
// are let go: whoever holds the phone now is not to be told.
func (s *Pushes) signedIn(ctx context.Context, rows []store.TokensOfRow) (map[person][]string, error) {
	out := map[person][]string{}
	var ended []string
	for _, r := range rows {
		ok, err := s.Sessions.Active(ctx, r.SessionID)
		if err != nil {
			return nil, err
		}
		if !ok {
			ended = append(ended, r.Token)
			continue
		}
		p := person{r.TenantID, r.DriverID}
		out[p] = append(out[p], r.Token)
	}
	s.drop(ctx, ended)
	return out, nil
}

// words is a notice as its driver reads it; false when it no longer holds,
// the load having moved on since.
func (s *Pushes) words(ctx context.Context, tenantID pgtype.UUID, n Notice) (push.Message, bool, error) {
	var none push.Message
	// The event was handled with other companies': what it says is read as
	// its own company's work.
	ctx = database.ForCompany(ctx, tenantID)
	driver := parse(n.DriverID)
	u, err := s.Users.Get(ctx, s.Pool, tenantID, driver)
	if errors.Is(err, identity.ErrNoUser) {
		return none, false, nil
	}
	if err != nil {
		return none, false, err
	}
	lang := text.English
	if u.Language != nil {
		lang = text.Or(*u.Language)
	}
	t := func(key string, args ...any) string { return text.T(lang, key, args...) }
	msg := push.Message{Data: map[string]string{"type": n.Kind}, TTL: keepTrying, Channel: notify.ChannelWork, Tag: "load:" + n.About}
	ref := shipments.ShortRef(n.Number)
	if n.LoadID != "" {
		msg.Data["load_id"], msg.Data["ref"] = n.LoadID, ref
	}
	if n.Kind == notify.PushMessage {
		msg.Channel, msg.Tag = notify.ChannelMessages, "message:"+n.About
		msg.Title, msg.Body = t("push.message"), t("push.message.all")
		if n.LoadID != "" {
			msg.Body = t("push.message.about", ref)
		}
		return msg, true, nil
	}

	load, err := s.Loads.Get(ctx, s.Pool, tenantID, parse(n.LoadID))
	if errors.Is(err, shipments.ErrNoShipment) {
		return none, false, nil
	}
	if err != nil {
		return none, false, err
	}
	theirs := load.DriverID == driver && load.Status != "cancelled"
	if theirs == (n.Kind == notify.PushCancelled) {
		return none, false, nil
	}
	to := load.DestinationAddress
	if load.DestinationCity != nil && *load.DestinationCity != "" {
		to = *load.DestinationCity
	}
	switch n.Kind {
	case notify.PushAssigned:
		msg.Title, msg.Body = t("push.assigned", ref), t("push.assigned.to", to)
		if load.EstimatedDelivery.Valid {
			msg.Body = t("push.assigned.due", to, text.ShortWhen(lang, load.EstimatedDelivery.Time.In(s.Location)))
		}
	case notify.PushChanged:
		msg.Title, msg.Body = t("push.changed", ref), t("push.changed.open")
		if n.Moved {
			msg.Body = t("push.changed.to", to)
		}
	case notify.PushCancelled:
		msg.Data["reason"] = n.Reason
		msg.Title, msg.Body = t("push.cancelled", ref), t("push.cancelled."+n.Reason)
	}
	return msg, true, nil
}

// send hands a batch to Expo. An error means none was taken.
func (s *Pushes) send(ctx context.Context, batch []outgoing) error {
	msgs := make([]push.Message, len(batch))
	for i, o := range batch {
		msgs[i] = o.msg
	}
	count := func(result string, n int) {
		metrics.Messages.WithLabelValues("push", s.Sender.Name(), result).Add(float64(n))
	}
	tickets, err := s.Sender.Send(ctx, msgs)
	if err != nil {
		count("retry", len(msgs))
		return err
	}
	var gone []string
	var keep store.KeepTicketsParams
	for i, t := range tickets {
		switch {
		case errors.Is(t.Err, push.ErrGone):
			gone = append(gone, msgs[i].To)
			count("skipped", 1)
		case t.Err != nil:
			// Something is wrong with the message or our account, which
			// sending it again doesn't change.
			s.Log.ErrorContext(ctx, "a push was refused", logger.Err(t.Err))
			count("failed", 1)
		default:
			count("sent", 1)
			if t.ID != "" {
				keep.Tokens, keep.Tickets = append(keep.Tokens, msgs[i].To), append(keep.Tickets, t.ID)
			}
		}
	}
	s.drop(ctx, gone)
	if len(keep.Tokens) > 0 {
		if err := s.q.KeepTickets(ctx, keep); err != nil {
			s.Log.WarnContext(ctx, "keep the pushes' tickets", logger.Err(err))
		}
	}
	return nil
}

// drop lets go of tokens; those that stay are found out the next time.
func (s *Pushes) drop(ctx context.Context, tokens []string) {
	if len(tokens) == 0 {
		return
	}
	if err := s.q.DropTokens(ctx, tokens); err != nil {
		s.Log.WarnContext(ctx, "let go of push tokens", logger.Err(err))
	}
}

func (s *Pushes) CheckReceipts(ctx context.Context) error {
	if s.Sender == nil {
		return nil
	}
	before := pgtype.Timestamptz{Time: s.Now().Add(-receiptsAfter), Valid: true}
	for {
		rows, err := s.q.TicketsBefore(ctx, store.TicketsBeforeParams{Before: before, MaxTickets: push.MaxReceipts})
		if err != nil || len(rows) == 0 {
			return err
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.TicketID
		}
		receipts, err := s.Sender.Receipts(ctx, ids)
		if err != nil {
			// Expo is away, not this job: they are asked about the next time.
			s.Log.WarnContext(ctx, "ask for the pushes' receipts", logger.Err(err))
			return nil
		}
		var gone []string
		refused := map[string]int{}
		for _, r := range rows {
			switch err := receipts[r.TicketID]; {
			case errors.Is(err, push.ErrGone):
				gone = append(gone, r.Token)
			case err != nil:
				refused[err.Error()]++
			}
		}
		for why, n := range refused {
			s.Log.ErrorContext(ctx, "Google or Apple refused pushes", slog.String("why", why), slog.Int("pushes", n))
			metrics.Messages.WithLabelValues("push", s.Sender.Name(), "failed").Add(float64(n))
		}
		s.drop(ctx, gone)
		// Those without a receipt too: Expo keeps them a day, and one not
		// there by now isn't coming.
		if err := s.q.ClearTickets(ctx, ids); err != nil {
			return err
		}
		if len(rows) < push.MaxReceipts {
			return nil
		}
	}
}

// parse is an ID from an event; one that isn't is null, which no driver has.
func parse(id string) pgtype.UUID {
	var u pgtype.UUID
	_ = u.Scan(id)
	return u
}
