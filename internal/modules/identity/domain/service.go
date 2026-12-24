package domain

import (
	"context"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/identity/store"
)

type Options struct {
	RegistrationsPerAddress int // in 15 minutes
}

type Service struct {
	module    *messaging.Module
	queries   *store.Queries // outside of transactions
	passwords *Passwords
	options   Options
}

func New(module *messaging.Module, options Options) *Service {
	return &Service{module: module, queries: store.New(module.DB), passwords: NewPasswords(), options: options}
}

func (s *Service) inTx(ctx context.Context, work func(q *store.Queries) error) error {
	return s.module.InTx(ctx, func(tx *messaging.Tx) error { return work(s.queries.WithTx(tx)) })
}
