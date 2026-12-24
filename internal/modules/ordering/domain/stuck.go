package domain

import (
	"context"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
)

// An order leaves these states within seconds. After this time something is wrong.
const stuckAfter = 5 * time.Minute

// Stuck counts the orders that wait too long, by what they wait in: a payment that is processing,
// an order that is paid and not completed, a refund that does not arrive.
func (s *Service) Stuck(ctx context.Context) (map[string]int64, error) {
	rows, err := store.New(s.module.DB).StuckOrders(ctx, s.module.Now().Add(-stuckAfter))
	if err != nil {
		return nil, err
	}
	numbers := map[string]int64{"processing": 0, "paid": 0, "refund_pending": 0} // 0 ends an alarm
	for _, row := range rows {
		numbers[row.WaitsIn] = row.Number
	}
	return numbers, nil
}
