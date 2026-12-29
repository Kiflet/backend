package domain

import (
	"crypto/rand"
	"time"
)

// trackingAlphabet is Crockford's: without the letters that are easily misread
// or misheard, between 1, I and L and between 0 and O. Customers read tracking
// numbers out over the phone, and are texted them.
const trackingAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// trackingCode is how many characters of it a number has. The 2^50 codes a day
// keep a number from being guessed, which matters since the tracking page is
// public.
const trackingCode = 10

// NewTrackingNumber is a number for a shipment booked on a day, such as
// ET-20261028-7K3M9QX2PA. Two the same are so unlikely that the database only
// refuses the second.
func NewTrackingNumber(day time.Time) string {
	code := make([]byte, trackingCode)
	_, _ = rand.Read(code) //nolint:errcheck // it never fails
	// 256 is a multiple of 32, so that every character is as likely.
	for i, b := range code {
		code[i] = trackingAlphabet[int(b)%len(trackingAlphabet)]
	}
	return "ET-" + day.Format("20060102") + "-" + string(code)
}
