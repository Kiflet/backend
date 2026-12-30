package domain

// Working are the numbers that the driver app works by, sent in its configuration so that
// they can be tuned after the pilot by a deploy rather than by a release of the app
// (Kiflet/mobile's docs/architecture.md, sections 5 to 7).
type Working struct {
	GPS GPS
	// Photos are resized to PhotoMaxPx on the long side, as JPEG at PhotoQuality: large
	// enough to read a waybill's stamp.
	PhotoMaxPx   int
	PhotoQuality float64
	// How often the app syncs while on screen, and in battery saver.
	SyncIntervalS       int
	SyncIntervalSavingS int
	// How long without data before the app offers to send a move by SMS.
	SMSFallbackAfterS int
}

// GPS is how the app records a trip, by the PWA's rules (its gps.js).
type GPS struct {
	// Moving: a position once the truck has moved over MovedM, at most every IntervalS,
	// and at least every MaxIntervalS.
	MovedM       int
	IntervalS    int
	MaxIntervalS int
	// Parked: within MovedM for ParkedAfterS. The GPS is off, with a balanced fix every
	// ParkedCheckS; over ParkedLeftM away is moving again.
	ParkedAfterS int
	ParkedCheckS int
	ParkedLeftM  int
	// Fixes vaguer than this are dropped.
	MaxAccuracyM int
	// Battery saver, chosen or under SavingBelowBattery (a fraction) and not charging: a
	// position every SavingIntervalS, parked checks every SavingParkedCheckS, fixes up to
	// SavingMaxAccuracyM.
	SavingBelowBattery float64
	SavingIntervalS    int
	SavingParkedCheckS int
	SavingMaxAccuracyM int
}

const (
	minute = 60 // in seconds, as the app takes them
	hour   = 60 * minute
)

// ToWorkBy are the numbers that the app is sent.
var ToWorkBy = Working{
	GPS: GPS{
		MovedM: 75, IntervalS: minute, MaxIntervalS: 5 * minute,
		ParkedAfterS: 10 * minute, ParkedCheckS: 5 * minute, ParkedLeftM: 150,
		MaxAccuracyM:       500,
		SavingBelowBattery: 0.2, SavingIntervalS: hour / 4, SavingParkedCheckS: hour / 4, SavingMaxAccuracyM: 3000,
	},
	PhotoMaxPx: 1280, PhotoQuality: 0.6,
	SyncIntervalS: minute, SyncIntervalSavingS: 5 * minute,
	SMSFallbackAfterS: hour / 4,
}
