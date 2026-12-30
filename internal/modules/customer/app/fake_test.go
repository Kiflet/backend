package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

var (
	now     = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
)

// link is the one texted with the load's delivery.
const link = "a-link-that-was-texted-to-its-receiver"

// played plays the modules that the use cases call. It has one load, of one company.
type played struct {
	pgx.Tx
	// fails are the errors of what is asked of anyone, by its name.
	fails map[string]error

	load     shipments.Shipment
	history  []shipments.PublicEvent
	phone    []shipments.PhoneShipment
	seen     *shipments.Seen
	accepted *proof.Delivery

	asked     []string // the names and phones that were asked for
	sent      identity.NewCode
	happened  []shipments.Change
	by        identity.Actor
	committed bool
	log       bytes.Buffer
}

func aLoad(status string) *played {
	return &played{
		fails: map[string]error{},
		load: shipments.Shipment{
			ID: uuid.New(), TenantID: uuid.New(), TrackingNumber: "ET-20261225-AAAAAAAAAA", Status: status,
			OriginCity: new("Addis Ababa"), DestinationCity: new("Adama"), CustomerName: "Parity Traders", CustomerPhone: "0921000001",
			ConsigneeName: new("Hana Girma"), ConsigneePhone: new("0921000002"),
		},
	}
}

func (p *played) clock() time.Time { return now }

func (p *played) logger() *slog.Logger { return slog.New(slog.NewTextHandler(&p.log, nil)) }

func (p *played) tracking() *Tracking {
	return NewTracking(TrackingDeps{DB: p, Loads: p, Companies: companiesOf{p}, Trail: p, Now: p.clock, Log: p.logger()})
}

func (p *played) lookups() *Lookups {
	return NewLookups(LookupsDeps{DB: p, Loads: p, Codes: p, Secret: []byte("a secret"), AppName: "Kiflet", Now: p.clock})
}

func (p *played) confirmations() *Confirmations {
	return NewConfirmations(ConfirmationsDeps{
		DB: p, Loads: p, Companies: companiesOf{p}, Proofs: p, Now: p.clock, Log: p.logger(),
	})
}

// Postgres.

func (p *played) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error {
	p.committed = true
	return nil
}
func (p *played) Rollback(context.Context) error { return nil }

// The shipments module.

func (p *played) ByTrackingNumber(_ context.Context, _ database.Conn, number string) (shipments.Shipment, error) {
	p.asked = append(p.asked, number)
	if err := p.fails["ByTrackingNumber"]; err != nil || number != p.load.TrackingNumber {
		return shipments.Shipment{}, orNoShipment(err)
	}
	return p.load, nil
}

func (p *played) ByConfirmToken(_ context.Context, _ database.Conn, token *string) (shipments.Shipment, error) {
	if err := p.fails["ByConfirmToken"]; err != nil || *token != link {
		return shipments.Shipment{}, orNoShipment(err)
	}
	return p.load, nil
}

func orNoShipment(err error) error {
	if err == nil {
		return shipments.ErrNoShipment
	}
	return err
}

func (p *played) PublicEvents(_ context.Context, _ database.Conn, load uuid.UUID) ([]shipments.PublicEvent, error) {
	if load != p.load.ID {
		return nil, errors.New("another load's history")
	}
	return p.history, p.fails["PublicEvents"]
}

func (p *played) ForPhone(_ context.Context, _ database.Conn, phone string) ([]shipments.PhoneShipment, error) {
	p.asked = append(p.asked, phone)
	return p.phone, p.fails["ForPhone"]
}

func (p *played) its(tenantID, id uuid.UUID) error {
	if tenantID != p.load.TenantID || id != p.load.ID {
		return errors.New("another load")
	}
	return nil
}

func (p *played) GetForUpdate(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	return p.load, errors.Join(p.its(tenantID, id), p.fails["GetForUpdate"])
}

func (p *played) SetCustomerConfirmation(
	_ context.Context, _ database.Conn, said shipments.CustomerConfirmation,
) (shipments.Shipment, error) {
	p.load.CustomerConfirmedAt, p.load.CustomerFeedback = &now, said.Feedback
	return p.load, errors.Join(p.its(said.TenantID, said.ID), p.fails["SetCustomerConfirmation"])
}

func (p *played) SetCustomerFeedback(
	_ context.Context, _ database.Conn, said shipments.CustomerFeedback,
) (shipments.Shipment, error) {
	p.load.CustomerFeedback = said.Feedback
	return p.load, errors.Join(p.its(said.TenantID, said.ID), p.fails["SetCustomerFeedback"])
}

func (p *played) Record(
	_ context.Context, _ *database.Tx, by identity.Actor, sh shipments.Shipment, happened shipments.Change,
) (bool, error) {
	p.by, p.happened = by, append(p.happened, happened)
	return true, errors.Join(p.its(sh.TenantID, sh.ID), p.fails["Record"])
}

// companiesOf plays the tenancy module.
type companiesOf struct{ *played }

func (c companiesOf) Get(_ context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error) {
	if id != c.load.TenantID {
		return tenancy.Company{}, errors.New("another company")
	}
	name := "Company"
	if _, ok := conn.(*database.Tx); ok {
		name = "Company, in the change"
	}
	return tenancy.Company{ID: id, Settings: tenancy.Settings{Name: "Abay Freight", CustomerLanguage: text.Amharic}}, c.fails[name]
}

// Tracking, in internal/service.

func (p *played) LastFix(_ context.Context, load shipments.Shipment) (*shipments.Seen, error) {
	return p.seen, errors.Join(p.its(load.TenantID, load.ID), p.fails["LastFix"])
}

// The proof module.

func (p *played) Accepted(_ context.Context, tenantID, load uuid.UUID) (*proof.Delivery, error) {
	if err := errors.Join(p.its(tenantID, load), p.fails["Accepted"]); err != nil {
		return nil, err
	}
	return p.accepted, nil
}

func (p *played) Picture(_ context.Context, tenantID, load, id uuid.UUID, n int) (proof.Picture, error) {
	if err := errors.Join(p.its(tenantID, load), p.fails["Picture"]); err != nil {
		return proof.Picture{}, err
	}
	if id != p.accepted.ID || n != 2 {
		return proof.Picture{}, apperror.NotFound("File not found.")
	}
	return proof.Picture{ContentType: "image/jpeg", Content: io.NopCloser(strings.NewReader("a photo"))}, nil
}

// The identity module.

func (p *played) Send(_ context.Context, n identity.NewCode) error {
	p.sent = n
	return p.fails["Send"]
}

func (p *played) Check(_ context.Context, phone string, purpose identity.CodePurpose, code string) error {
	if phone != "0911234567" || purpose != identity.CodeTracking || code != "123456" {
		return identity.ErrCodeInvalid
	}
	return p.fails["Check"]
}
