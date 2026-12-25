package domain

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/store"
)

// A payment that has ended can still change at the provider, and the reports about it can get lost.
// So the worker keeps asking: after CheckAfter, and then each time after twice as long.
const (
	askAgain   = 10 * time.Second    // after a question that got no answer
	keepAsking = 30 * 24 * time.Hour // after the end of a payment, see docs/adr/0022-rechecks.md
	rechecks   = 10                  // per round, which bounds what a long queue asks of the provider
)

// Settle sends the refunds, and asks about payments that the provider did not report. After those
// it asks about some that have ended. It takes one payment after the other and stops after a while,
// so that a stop of the process does not have to wait for a long round.
//
// shortcut: with a provider that needs seconds for an answer, one process settles only a few
// payments per round. Ask in parallel once the queue grows.
func (s *Service) Settle(ctx context.Context) error {
	if here, err := s.Here(ctx); err != nil || !here {
		return err
	}
	rechecked := 0
	for started := time.Now(); time.Since(started) < 10*time.Second; {
		now := s.module.Now()
		soonest := now.Add(s.options.CheckAfter)
		payment, err := s.queries.ClaimUnsettled(ctx, store.ClaimUnsettledParams{Now: now, NextCheck: soonest})
		isOpen := err == nil
		if errors.Is(err, pgx.ErrNoRows) && rechecked < rechecks {
			rechecked++
			payment, err = s.queries.ClaimEnded(ctx, store.ClaimEndedParams{Now: now, Soonest: soonest, LastEnd: now.Add(-keepAsking)})
		}
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(moved(err), public.ErrMoved) {
			return nil
		}
		if err != nil {
			return err
		}
		err = s.settle(ctx, payment)
		noAnswer := errors.Is(err, provider.ErrNoAnswer)
		if noAnswer {
			s.options.Log.WarnContext(ctx, "payment not settled", "payment", payment.ID, logging.Error(err))
		}
		if isOpen && (noAnswer || errors.Is(err, provider.ErrNotReached)) {
			if err := s.askSoon(ctx, payment); err != nil {
				return err
			}
		}
		switch {
		case err == nil, noAnswer && isOpen:
			// Go on with the next one.
		case noAnswer: // a recheck can wait until the provider answers again
			return nil
		case errors.Is(moved(err), public.ErrMoved): // the other place asks the provider again
			return nil
		default:
			return fmt.Errorf("payment %s: %w", payment.ID, err) // the next round goes on with the others
		}
	}
	return nil
}

func (s *Service) settle(ctx context.Context, payment store.Payment) error {
	if payment.RefundRequestedAt != nil && payment.ProviderRef != nil {
		charge, err := s.options.Provider.Refund(ctx, *payment.ProviderRef)
		if err != nil || charge.Status != "refunded" {
			return err // most refunds take a moment, their webhook comes later
		}
		return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
			return s.apply(ctx, tx, q, payment, report{status: charge.Status})
		})
	}
	charge, err := s.options.Provider.FindCharge(ctx, payment.ID.String())
	hasCharge := !errors.Is(err, provider.ErrNoCharge)
	if err != nil && hasCharge {
		return err
	}
	if !hasCharge && s.module.Now().Before(payment.CreatedAt.Add(s.options.CheckAfter)) {
		return s.askSoon(ctx, payment) // the call that starts the charge may still be on its way
	}
	return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		if _, err := q.LockPayment(ctx, payment.ID); err != nil {
			return err
		}
		notReceived := "not_received"
		says := report{status: "failed", failureCode: &notReceived}
		if hasCharge {
			if err := q.SetCharge(ctx, store.SetChargeParams{ID: payment.ID, ProviderRef: &charge.ID}); err != nil {
				return err
			}
			says = report{status: charge.Status, failureCode: charge.FailureCode}
		}
		if err := s.apply(ctx, tx, q, payment, says); err != nil {
			return err
		}
		return q.EndChecks(ctx, store.EndChecksParams{ID: payment.ID, LastEnd: s.module.Now().Add(-keepAsking)})
	})
}

// askSoon lets the worker ask again in a moment, and not after CheckAfter: the provider is late already.
func (s *Service) askSoon(ctx context.Context, payment store.Payment) error {
	err := s.queries.AskSoon(ctx, store.AskSoonParams{ID: payment.ID, NextCheck: s.module.Now().Add(askAgain)})
	if errors.Is(moved(err), public.ErrMoved) {
		return nil // the worker of the other place asks
	}
	return err
}
