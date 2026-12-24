// Package domain holds the rules of learning: who owns a course, progress and reviews.
package domain

import (
	"context"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	catalog "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/store"
)

type Service struct {
	module  *messaging.Module
	queries *store.Queries // outside of transactions
	catalog catalog.Catalog
}

func New(module *messaging.Module, catalog catalog.Catalog) *Service {
	s := &Service{module: module, queries: store.New(module.DB), catalog: catalog}
	messaging.SubscribeInTx(module, "OrderPaid", s.orderPaid)
	messaging.SubscribeInTx(module, "PaymentRefunded", s.paymentRefunded)
	return s
}

func (s *Service) inTx(ctx context.Context, work func(tx *messaging.Tx, q *store.Queries) error) error {
	return s.module.InTx(ctx, func(tx *messaging.Tx) error { return work(tx, s.queries.WithTx(tx)) })
}
