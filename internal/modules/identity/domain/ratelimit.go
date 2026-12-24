package domain

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/identity/store"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

const rateLimitWindow = 15 * time.Minute

// limitKey is a hash, so the table holds neither emails nor addresses.
func limitKey(parts ...string) []byte {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return sum[:]
}

// takeAttempt counts an attempt before it runs, so that parallel attempts cannot pass the limit.
func (s *Service) takeAttempt(ctx context.Context, key []byte, limit int) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		// There may be no row to lock yet, so the lock is a number made from the key.
		if err := q.LockRateLimit(ctx, int64(binary.BigEndian.Uint64(key))); err != nil {
			return err
		}
		now := s.module.Now()
		hits, err := q.RateLimitHits(ctx, store.RateLimitHitsParams{Key: key, Since: now.Add(-rateLimitWindow)})
		if err != nil {
			return err
		}
		if len(hits) >= limit {
			free := hits[len(hits)-limit].Add(rateLimitWindow)
			return &problem.Error{Code: problem.RateLimited, RetryAfter: free.Sub(now)}
		}
		return q.AddRateLimitHit(ctx, store.AddRateLimitHitParams{ID: messaging.NewID(), Key: key, At: now})
	})
}
