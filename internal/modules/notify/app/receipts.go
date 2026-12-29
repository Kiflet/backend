package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/push"
)

// receiptsAfter is how long Expo says to wait before asking what became of a
// push.
const receiptsAfter = 15 * time.Minute

// CheckReceipts asks what became of the pushes sent a while ago, and lets go
// of the phones that no longer have the app.
func (p *Pushes) CheckReceipts(ctx context.Context) error {
	if p.sender == nil {
		return nil
	}
	before := p.now().Add(-receiptsAfter)
	for {
		rows, err := p.q.TicketsBefore(ctx, store.TicketsBeforeParams{Before: &before, MaxTickets: push.MaxReceipts})
		if err != nil || len(rows) == 0 {
			return err
		}
		tickets := make([]string, len(rows))
		for i, r := range rows {
			tickets[i] = r.TicketID
		}
		receipts, err := p.sender.Receipts(ctx, tickets)
		if err != nil {
			// Expo is away, not this job: they are asked about the next time.
			p.log.WarnContext(ctx, "ask for the pushes' receipts", logger.Err(err))
			return nil
		}
		p.settle(ctx, rows, receipts)
		// Those without a receipt too: Expo keeps them a day, and one not there
		// by now isn't coming.
		if err := p.q.ClearTickets(ctx, tickets); err != nil {
			return err
		}
		if len(rows) < push.MaxReceipts {
			return nil
		}
	}
}

// settle acts on receipts: the phones without the app are let go, and what
// Google or Apple refused is logged once for each reason.
func (p *Pushes) settle(ctx context.Context, rows []store.TicketsBeforeRow, receipts map[string]error) {
	var gone []string
	refused := map[string]int{}
	for _, r := range rows {
		err := receipts[r.TicketID]
		if errors.Is(err, push.ErrGone) {
			gone = append(gone, r.Token)
		} else if err != nil {
			refused[err.Error()]++
		}
	}
	for why, pushes := range refused {
		p.log.ErrorContext(ctx, "Google or Apple refused pushes", slog.String("why", why), slog.Int("pushes", pushes))
		p.count("failed", pushes)
	}
	p.drop(ctx, gone)
}
