package domain

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"net/netip"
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
		if err := s.checkLimit(ctx, q, key, limit); err != nil {
			return err
		}
		return s.addHit(ctx, q, key)
	})
}

// checkLimit refuses when the key has used up its attempts. It counts nothing.
func (s *Service) checkLimit(ctx context.Context, q *store.Queries, key []byte, limit int) error {
	now := s.module.Now()
	hits, err := q.RateLimitHits(ctx, store.RateLimitHitsParams{Key: key, Since: now.Add(-rateLimitWindow)})
	if err != nil {
		return err
	}
	if len(hits) >= limit {
		free := hits[len(hits)-limit].Add(rateLimitWindow)
		return &problem.Error{Code: problem.RateLimited, RetryAfter: free.Sub(now)}
	}
	return nil
}

func (s *Service) addHit(ctx context.Context, q *store.Queries, key []byte) error {
	return q.AddRateLimitHit(ctx, store.AddRateLimitHitParams{ID: messaging.NewID(), Key: key, At: s.module.Now()})
}

// network is what the limits count as one client. A home or a server gets a /64 of IPv6, and could
// use a new address of it for every attempt.
func network(address string) string {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Unmap().Is4() {
		return address
	}
	return netip.PrefixFrom(ip.WithZone(""), 64).Masked().String()
}
