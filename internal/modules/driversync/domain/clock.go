package domain

import "time"

// slowUpload is the longest that a request is believed to have taken to arrive.
const slowUpload = 10 * time.Minute

// Clock is a phone's clock against ours. Phones are often set to the wrong time, and
// everything that one recorded is stamped with its clock. The difference when the request
// arrived corrects every time in it, however small: a phone a minute slow would otherwise
// report a move made just after the office's as made before it, and have it refused as out
// of date.
type Clock struct {
	now time.Time
	// Offset is what to add to the phone's times; nil when it didn't say what time it
	// has.
	Offset *time.Duration
}

// ClockOf is the clock of a phone that said it was some time (nil when it didn't say) in
// a request that arrived then. Arrived means when the request's headers did, before a
// body with photos had uploaded, so that a slow upload doesn't pass for a slow clock.
func ClockOf(says *time.Time, arrived, now time.Time) Clock {
	if arrived.IsZero() || arrived.After(now) || now.Sub(arrived) > slowUpload {
		arrived = now
	}
	c := Clock{now: now}
	if says != nil {
		c.Offset = new(arrived.Sub(*says))
	}
	return c
}

// Shift is a time of the phone's in ours.
func (c Clock) Shift(t time.Time) time.Time {
	if c.Offset == nil {
		return t
	}
	return t.Add(*c.Offset)
}

// When is when something happened that the phone recorded then: now when it didn't say
// (zero), or says a time that hasn't come yet.
func (c Clock) When(recorded time.Time) time.Time {
	if recorded.IsZero() {
		return c.now
	}
	if t := c.Shift(recorded); t.Before(c.now) {
		return t
	}
	return c.now
}
