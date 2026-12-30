package app

import (
	"context"
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/modules/tracking/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Partitions keep the positions one table a day, which the timed jobs make ahead and
// drop whole.
type Partitions struct{ db database.Conn }

// NewPartitions makes Partitions.
func NewPartitions(db database.Conn) *Partitions { return &Partitions{db: db} }

// Make makes the tables of the days ahead, and those of days within keep whose
// positions came before their table existed. It says how many it made.
func (p *Partitions) Make(ctx context.Context, daysAhead int, keep time.Duration) (int, error) {
	made, err := store.New(p.db).MaintainTrackingPartitions(ctx, store.MaintainTrackingPartitionsParams{
		DaysAhead: int32(daysAhead), KeepDays: int32(keep / (24 * time.Hour)),
	})
	if err != nil {
		return 0, fmt.Errorf("make the tables of the days: %w", err)
	}
	return int(made), nil
}

// Drop drops the days that end before a moment, and says how many.
func (p *Partitions) Drop(ctx context.Context, before time.Time) (int, error) {
	dropped, err := store.New(p.db).DropOldTrackingPartitions(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("drop old days: %w", err)
	}
	return int(dropped), nil
}
