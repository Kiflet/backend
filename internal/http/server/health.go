package server

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// databaseWait is how long the database has to say that it is there.
const databaseWait = 2 * time.Second

// mountHealth adds what whoever runs the server asks of it: whether it is up, whether it is
// ready for requests, and its figures for Prometheus, for whoever has METRICS_TOKEN.
func (s *Server) mountHealth(r chi.Router) {
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { say(w, "ok") })
	r.Get("/readyz", s.ready)
	if token := s.Config.Monitoring.MetricsToken; token != "" {
		r.With(requireToken(token)).Handle("/metrics", promhttp.Handler())
	}
}

// ready says whether the database is reachable, for load balancers.
func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), databaseWait)
	defer cancel()
	if err := s.Database.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	say(w, "ready")
}

// requireToken shows nothing to anyone without a token of the server's own.
func requireToken(token string) func(http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// say answers with a few words of plain text.
func say(w http.ResponseWriter, words string) {
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, words) //nolint:errcheck // the client has gone: no one is left to tell
}
