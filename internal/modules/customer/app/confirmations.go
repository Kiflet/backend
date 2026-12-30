package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// db is database.Pool, as the use cases use it.
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// deliveredLoads are the loads by the links texted with them, and what their
// receivers answer (shipments/app.Service).
type deliveredLoads interface {
	ByConfirmToken(ctx context.Context, conn database.Conn, token *string) (shipments.Shipment, error)
	GetForUpdate(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (shipments.Shipment, error)
	SetCustomerConfirmation(
		ctx context.Context, conn database.Conn, said shipments.CustomerConfirmation,
	) (shipments.Shipment, error)
	SetCustomerFeedback(
		ctx context.Context, conn database.Conn, said shipments.CustomerFeedback,
	) (shipments.Shipment, error)
	Record(
		ctx context.Context, tx *database.Tx, by identity.Actor, sh shipments.Shipment, happened shipments.Change,
	) (bool, error)
}

// proofs are the deliveries that drivers recorded (proof/app.Proofs).
type proofs interface {
	// Accepted is a load's proof, nil without one.
	Accepted(ctx context.Context, tenantID, load uuid.UUID) (*proof.Delivery, error)
	Picture(ctx context.Context, tenantID, load, id uuid.UUID, n int) (proof.Picture, error)
}

// Confirmations are what the link texted with a delivery opens: the delivery, its
// pictures, and the receiver's answer.
type Confirmations struct {
	db        db
	loads     deliveredLoads
	companies companies
	proofs    proofs
	now       func() time.Time
	log       *slog.Logger
}

// ConfirmationsDeps are what Confirmations needs of the rest of the app.
type ConfirmationsDeps struct {
	DB        db
	Loads     deliveredLoads
	Companies companies
	Proofs    proofs
	Now       func() time.Time
	Log       *slog.Logger
}

// NewConfirmations makes Confirmations.
func NewConfirmations(d ConfirmationsDeps) *Confirmations {
	return &Confirmations{
		db: d.DB, loads: d.Loads, companies: d.Companies, proofs: d.Proofs, now: d.Now, log: d.Log,
	}
}

// shortestLink is the length under which a token can't be one that we gave.
const shortestLink = 20

// open finds the load that a link is for, while the link works, and goes on as the
// load's company.
func (c *Confirmations) open(ctx context.Context, token string) (context.Context, shipments.Shipment, error) {
	if len(token) < shortestLink {
		return ctx, shipments.Shipment{}, domain.ErrLinkGone
	}
	load, err := c.loads.ByConfirmToken(ctx, c.db, &token)
	if apperror.IsNotFound(err) || err == nil && !domain.LinkWorks(load, c.now()) {
		return ctx, shipments.Shipment{}, domain.ErrLinkGone
	}
	if err != nil {
		return ctx, shipments.Shipment{}, err
	}
	return database.ForCompany(ctx, load.TenantID), load, nil
}

// Delivery is what a link shows.
func (c *Confirmations) Delivery(ctx context.Context, token string) (*domain.Delivery, error) {
	ctx, load, err := c.open(ctx, token)
	if err != nil {
		return nil, err
	}
	company, err := c.companies.Get(ctx, c.db, load.TenantID)
	if err != nil {
		return nil, err
	}
	shown, err := c.proofs.Accepted(ctx, load.TenantID, load.ID)
	if err != nil { // the receiver can still say how the load arrived
		c.log.ErrorContext(ctx, "confirmation page shown without the proof", logger.Err(err))
	}
	return domain.DeliveryOf(load, company, shown), nil
}

// Picture opens a picture of the delivery's proof: 0 is the signature, then come the
// photos.
func (c *Confirmations) Picture(ctx context.Context, token string, n int) (proof.Picture, error) {
	ctx, load, err := c.open(ctx, token)
	if err != nil {
		return proof.Picture{}, err
	}
	shown, err := c.proofs.Accepted(ctx, load.TenantID, load.ID)
	if err != nil {
		return proof.Picture{}, err
	}
	if shown == nil {
		return proof.Picture{}, domain.ErrNoPicture
	}
	picture, err := c.proofs.Picture(ctx, load.TenantID, load.ID, shown.ID, n)
	if apperror.IsNotFound(err) {
		return proof.Picture{}, domain.ErrNoPicture
	}
	return picture, err
}

// Answer records how the load arrived; a problem alerts the office. The load is
// locked, so that a link opened on two phones, or tapped twice, records one answer.
func (c *Confirmations) Answer(ctx context.Context, token string, answer domain.Answer) error {
	ctx, opened, err := c.open(ctx, token)
	if err != nil {
		return err
	}
	if answer, err = answer.Read(); err != nil {
		return err
	}
	return c.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		load, err := c.loads.GetForUpdate(ctx, tx, opened.TenantID, opened.ID)
		if err != nil {
			return err
		}
		if load.Status != shipments.StatusDelivered {
			return domain.ErrLinkGone
		}
		if answer.AlreadyIn(load) {
			return nil
		}
		return c.keep(ctx, tx, load, answer)
	})
}

// keep puts an answer in the load and in its history, as its receiver's.
func (c *Confirmations) keep(
	ctx context.Context, tx *database.Tx, load shipments.Shipment, answer domain.Answer,
) error {
	happened := shipments.Change{Type: "customer_issue", Note: answer.Note, OccurredAt: c.now()}
	var err error
	if answer.Received {
		happened.Type, happened.Public = "customer_confirmed", true
		load, err = c.loads.SetCustomerConfirmation(ctx, tx, shipments.CustomerConfirmation{
			ID: load.ID, TenantID: load.TenantID, Feedback: database.OrNull(answer.Note),
		})
	} else {
		load, err = c.loads.SetCustomerFeedback(ctx, tx, shipments.CustomerFeedback{
			ID: load.ID, TenantID: load.TenantID, Feedback: &answer.Note,
		})
	}
	if err != nil {
		return err
	}
	if happened.Company, err = c.companies.Get(ctx, tx, load.TenantID); err != nil {
		return err
	}
	receiver, _ := shipments.Receiver(load)
	by := identity.Actor{TenantID: load.TenantID, Name: receiver, Source: identity.SourceCustomer}
	_, err = c.loads.Record(ctx, tx, by, load, happened)
	return err
}
