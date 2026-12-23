// Package service holds the rules of the shop. Each method is one use case and opens its own
// transactions. It knows nothing about HTTP.
package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	db *pgxpool.Pool
}

func New(db *pgxpool.Pool) *Service {
	return &Service{db: db}
}

// Ready returns an error when the database does not answer.
func (s *Service) Ready(ctx context.Context) error {
	return s.db.Ping(ctx)
}
