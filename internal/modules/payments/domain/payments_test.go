package domain

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

// Nothing was stored, so ordering may let the learner try again at once.
func TestAPaymentDoesNotStartWithoutItsDatabase(t *testing.T) {
	db, err := database.Open("postgres://nobody@127.0.0.1:1/nothing", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log := slog.New(slog.DiscardHandler)
	s := New(messaging.NewBus(nil, time.Now, log).Module("payments", db), Options{Log: log})
	err = s.Start(context.Background(), public.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 1, Currency: "USD"})
	if !errors.Is(err, public.ErrUnavailable) {
		t.Errorf("the answer is %v", err)
	}
}
