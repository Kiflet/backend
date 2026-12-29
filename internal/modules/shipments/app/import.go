package app

import (
	"context"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// CheckImport reads a file of loads to book, and says what is wrong with each.
func (d *Dispatch) CheckImport(file []byte) (domain.Import, error) {
	return domain.ReadImport(file, d.zone, d.now())
}

// BookImport books every load of a file, in its order, or none of them: a file
// with a bad row books nothing.
func (d *Dispatch) BookImport(ctx context.Context, by identity.Actor, file []byte) ([]shipments.Shipment, error) {
	read, err := d.CheckImport(file)
	if err != nil {
		return nil, err
	}
	if read.Bad > 0 {
		return nil, apperror.Invalid("file",
			"Some rows can't be booked. Check the file, correct them and send it again.")
	}
	var booked []shipments.Shipment
	err = d.dispatch(ctx, by, func(ctx context.Context, c dispatching) error {
		if err := c.requireWritable(ctx); err != nil {
			return err
		}
		booked = make([]shipments.Shipment, len(read.Rows))
		for i, row := range read.Rows {
			if booked[i], err = c.book(ctx, row.Details, Crew{}); err != nil {
				return err
			}
		}
		c.audit.Write(ctx, c.tx, audit.Entry{
			Action: "shipments_imported", EntityType: "tenant", EntityID: c.company.ID,
			NewValue: map[string]any{"shipments": len(booked)},
		}.By(by))
		return nil
	})
	return booked, err
}
