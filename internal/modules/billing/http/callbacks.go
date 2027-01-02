package http

import (
	"errors"
	"log/slog"
	"net/http"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/payments"
)

// Callbacks answer the payment providers' calls, by the provider's code: how a payment went
// and, for one whose payers pay by reference, the look-ups before it. Each is checked by the
// provider's secret or signature. They aren't of the API, so not in its specification
// (docs/architecture.md, section 11).
func Callbacks(providers app.Providers, ledger payments.Ledger, log *slog.Logger) map[string]http.Handler {
	out := map[string]http.Handler{}
	for _, p := range providers {
		if called, ok := p.(payments.Callbacks); ok {
			out[p.Code()] = called.Handler(ledger, refuse(log))
		}
	}
	return out
}

// refuse answers a call that failed: 401 for one that isn't signed or signed in, 400 for one
// that can't be read, and otherwise what billing refused.
func refuse(log *slog.Logger) payments.ErrorWriter {
	errs := apihttp.NewErrors(log)
	return func(w http.ResponseWriter, r *http.Request, err error) {
		switch {
		case errors.Is(err, payments.ErrBadSignature), errors.Is(err, payments.ErrUnauthorized):
			log.WarnContext(r.Context(), "payment provider call refused",
				logger.Err(err), slog.String("path", r.RequestURI))
			apihttp.WriteFailure(w, r, http.StatusUnauthorized,
				apihttp.Failure{Code: "unauthorized", Message: "The call could not be verified."})
		case errors.Is(err, payments.ErrMalformed):
			apihttp.WriteFailure(w, r, http.StatusBadRequest,
				apihttp.Failure{Code: "validation_error", Message: "The call could not be read."})
		default:
			errs.Write(w, r, text.English, err)
		}
	}
}
