package app

import (
	"context"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/metrics"
)

// Report records what the provider says became of a text it took, and says
// whether that changed anything. A report that isn't the end of it changes
// nothing. One that names no text is kept for a day: the provider may report
// before the sender has stored the name it gave the text, and storing that
// applies the report.
func (t *Texts) Report(ctx context.Context, r notify.TextReport) (bool, error) {
	delivery, final := domain.ParseDelivery(r.Status)
	if !final || r.MessageID == "" {
		return false, nil
	}
	why := ""
	if delivery == domain.Undelivered {
		if why = domain.Cut(r.Detail, errorLength); why == "" {
			why = "the network could not deliver it"
		}
	}
	if now := t.now(); r.At.IsZero() || r.At.After(now) {
		r.At = now
	}
	provider, word := t.provider.Name(), string(delivery)
	changed, err := t.record(ctx, store.RecordTextReportParams{
		Provider: &provider, ProviderMessageID: &r.MessageID, Delivery: &word, DeliveryAt: &r.At,
		LastError: database.OrNull(why),
	})
	if err != nil || !changed {
		return false, err
	}
	metrics.SMSDeliveries.WithLabelValues(provider, word).Inc()
	return true, nil
}

// record stores a report with its text, or keeps it until there is one, and
// says whether a text changed.
func (t *Texts) record(ctx context.Context, r store.RecordTextReportParams) (bool, error) {
	n, err := t.q.RecordTextReport(ctx, r)
	if err != nil || n > 0 {
		return n > 0, err
	}
	kept, err := t.q.KeepEarlyTextReport(ctx, store.KeepEarlyTextReportParams{
		Provider: *r.Provider, ProviderMessageID: *r.ProviderMessageID,
		Delivery: *r.Delivery, DeliveryAt: *r.DeliveryAt, LastError: r.LastError,
	})
	if err != nil {
		return false, err
	}
	// The text may have been stored meanwhile: before the report was kept,
	// which then it wasn't, or after, and before the sender looked for it.
	if kept == 0 {
		n, err = t.q.RecordTextReport(ctx, r)
	} else {
		n, err = t.q.ApplyEarlyTextReports(ctx)
	}
	return n > 0, err
}
