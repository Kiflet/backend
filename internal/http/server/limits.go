package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/httprate"
	httprateredis "github.com/go-chi/httprate-redis"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// limits are how many requests are taken a minute.
type limits struct {
	// By address. Signing in has an allowance of its own: an account locks after
	// five wrong passwords anyway, and a depot's drivers often reach the internet
	// through one carrier address. strict is for what sends a code or checks one,
	// lookup for what finds a record by a number or a link, and general for
	// everything.
	signIn, strict, lookup, general middleware

	// The driver app's API is limited per driver instead, by token, since
	// a depot's phones, or a whole town's, may share one carrier address.
	// The address's own allowance only bounds tokens that aren't good.
	perDriver, driverAddress middleware

	// perKey is a company's own system's, by its key.
	perKey middleware
}

const (
	// driverRequestsPerMinute is one driver's allowance on the driver app's
	// API: a phone syncs about once a minute, and more often only to send
	// what it saved while offline.
	driverRequestsPerMinute = 300
	// apiRequestsPerMinute is each API key's allowance (AC-046.3).
	apiRequestsPerMinute = 300
)

func (s *Server) limits() limits {
	l := limits{
		signIn:        s.limit("sign_in", 30, byAddress),
		strict:        s.limit("strict", 10, byAddress),
		lookup:        s.limit("lookup", 60, byAddress),
		general:       s.limit("general", 600, byAddress),
		perDriver:     s.limit("driver", driverRequestsPerMinute, byToken),
		perKey:        s.limit("api_key", apiRequestsPerMinute, byKey),
		driverAddress: func(next http.Handler) http.Handler { return next },
	}
	if n := s.Config.HTTP.DriverAPIPerAddress; n > 0 {
		l.driverAddress = s.limit("driver_address", n, byAddress)
	}
	return l
}

// limit allows n requests a minute for each key. With Redis the count is
// every instance's together, so the limit holds however a client's
// requests are spread; if Redis doesn't answer in a moment (connectRedis's
// timeouts), each instance counts on its own until it does.
func (s *Server) limit(name string, n int, key httprate.KeyFunc) middleware {
	opts := []httprate.Option{httprate.WithLimitHandler(tooManyRequests)}
	if s.Redis != nil {
		opts = append(opts, httprateredis.WithRedisLimitCounter(&httprateredis.Config{
			Client:          s.Redis,
			PrefixKey:       "kiflet:limit:" + name,
			FallbackTimeout: 100 * time.Millisecond,
			OnError: func(err error) {
				s.Log.Warn("redis: request limit", logger.Err(err), slog.String("limit", name))
			},
			OnFallbackChange: func(on bool) {
				v := 0.0
				if on {
					v = 1
				}
				metrics.LimitsLocal.WithLabelValues(name).Set(v)
				s.Log.Warn("redis: request limits counted per instance",
					slog.Bool("local", on), slog.String("limit", name))
			},
		}))
	}
	return httprate.LimitBy(n, time.Minute, key, opts...)
}

// byAddress limits whoever is behind an address.
func byAddress(r *http.Request) (string, error) { return identity.ClientFrom(r.Context()).IP, nil }

// byToken limits one driver's phone, from whatever address, by the bearer
// token, hashed so that no token is kept in Redis. A request without one is
// keyed by its address, and refused by requireDriver.
func byToken(r *http.Request) (string, error) {
	token, ok := bearer(r)
	if !ok {
		return "address:" + identity.ClientFrom(r.Context()).IP, nil
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:16]), nil
}

// byKey limits a company's own system, by its key, hashed as a token is.
func byKey(r *http.Request) (string, error) {
	sum := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	return hex.EncodeToString(sum[:8]), nil
}

// tooManyRequests answers a request past its limit: in the reader's language,
// where the reader is a customer.
func tooManyRequests(w http.ResponseWriter, r *http.Request) {
	msg := "Too many requests. Wait a minute and try again."
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		http.Error(w, msg, http.StatusTooManyRequests)
		return
	}
	if forCustomers(r) {
		msg = text.T(customersLanguage(r), "error.slow_down_detail")
	}
	refuse(w, r, http.StatusTooManyRequests, "rate_limited", msg)
}

// forCustomers says whether the request is for one of the operations of
// customers' pages.
func forCustomers(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/v1/track/") || strings.HasPrefix(r.URL.Path, "/api/v1/confirm/")
}

// customersLanguage is the one chosen with ?lang=, or else the browser's.
func customersLanguage(r *http.Request) string {
	if chosen := r.URL.Query().Get("lang"); text.Valid(chosen) {
		return chosen
	}
	return cmp.Or(text.Accept(r.Header.Get("Accept-Language")), text.English)
}
