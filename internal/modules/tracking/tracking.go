// Package tracking is the tracking module (docs/architecture.md, section 4): where
// the drivers' phones say they are (FR-019, FR-025 to FR-028). It owns
// tracking_events, every position sent, a table a day, and driver_positions, the newest
// of each driver and since when they have been standing there.
//
// Its use cases are in app: Positions takes in what the phones send, Live tells the
// dashboards of the trucks that moved, Trips are the roads that loads were driven, Map
// is where everyone is now, and Partitions keeps the tables of the days.
package tracking

import "github.com/kiflet/backend/internal/modules/tracking/domain"

// Fix is where a driver's phone was at a moment.
type Fix = domain.Fix

// Sent is what a driver's phone sends of where it was.
type Sent = domain.Sent

// Batch is a driver's fixes from one sync.
type Batch = domain.Batch
