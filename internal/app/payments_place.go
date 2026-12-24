package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

// paymentsPlace gives ordering the payments of the place where they work now: the module in this
// process, or the service. The database of the core knows the place. It is read for each call, so
// a cut-over needs no restart, and all processes change over at the same moment.
type paymentsPlace struct {
	module  *payments.Service
	service public.Payments // nil without one
}

// While payments moves, a start waits for the new place. Longer than this nobody should have to.
const waitForMove = 5 * time.Second

func (p paymentsPlace) Start(ctx context.Context, start public.Start) error {
	ctxWait, cancel := context.WithTimeout(ctx, waitForMove)
	defer cancel()
	for {
		err := p.start(ctx, start)
		if !errors.Is(err, public.ErrMoved) {
			return err
		}
		// Nothing has started in either place, so it is safe to ask again.
		select {
		case <-ctxWait.Done():
			return errors.Join(public.ErrUnavailable, err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (p paymentsPlace) start(ctx context.Context, start public.Start) error {
	place, err := p.now(ctx)
	if err != nil {
		return errors.Join(public.ErrUnavailable, err) // nobody was asked yet
	}
	return place.Start(ctx, start)
}

// Known does not wait. The next round of the job asks again.
func (p paymentsPlace) Known(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	place, err := p.now(ctx)
	if err != nil {
		return nil, err
	}
	return place.Known(ctx, ids)
}

func (p paymentsPlace) now(ctx context.Context) (public.Payments, error) {
	place, err := p.module.Place(ctx)
	switch {
	case err != nil:
		return nil, err
	case place != payments.Away:
		return p.module, nil // while it moves, the module answers ErrMoved
	case p.service == nil:
		return nil, errors.New("payments has moved into its service, and MARKET_PAYMENTS_URL is not set")
	}
	return p.service, nil
}
