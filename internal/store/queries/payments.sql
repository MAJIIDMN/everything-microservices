-- name: LockOwnOrder :one
SELECT * FROM orders WHERE id = $1 AND user_id = $2 FOR NO KEY UPDATE;

-- name: LockOrder :one
SELECT * FROM orders WHERE id = $1 FOR NO KEY UPDATE;

-- name: CountPublished :one
SELECT count(*) FROM courses WHERE id = ANY(sqlc.arg(course_ids)::uuid[]) AND status = 'published';

-- name: HasOpenPayment :one
SELECT EXISTS (SELECT FROM payments WHERE order_id = $1 AND status = 'processing');

-- name: CreatePayment :one
INSERT INTO payments (id, order_id, amount_minor, currency, status, next_check_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'processing', $5, sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- name: Payment :one
SELECT * FROM payments WHERE id = $1;

-- name: PaymentOfCharge :one
SELECT * FROM payments WHERE provider_ref = $1;

-- name: LatestPayments :many
SELECT DISTINCT ON (order_id) *
FROM payments
WHERE order_id = ANY(sqlc.arg(order_ids)::uuid[])
ORDER BY order_id, id DESC;

-- name: SetCharge :exec
UPDATE payments SET provider_ref = $2 WHERE id = $1;

-- name: SetPaymentStatus :exec
-- A refund keeps the reason why the attempt failed.
UPDATE payments
SET status = $2, failure_code = COALESCE(sqlc.narg(failure_code), failure_code), updated_at = sqlc.arg(now)
WHERE id = $1;

-- name: RequestRefund :exec
-- The worker sends it to the provider.
UPDATE payments
SET refund_requested_at = sqlc.arg(now)::timestamptz, next_check_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);

-- name: SetOrderStatus :exec
UPDATE orders SET status = $2 WHERE id = $1;

-- name: CompleteOrder :exec
UPDATE orders SET status = 'completed', completed_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id);

-- name: RecordEvent :execrows
-- Changes no row when the event was here before.
INSERT INTO provider_events (provider_event_id, type, charge_id, payload, received_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: EventsOfCharge :many
SELECT payload FROM provider_events WHERE charge_id = $1 ORDER BY received_at;

-- name: CapturedPayment :one
SELECT * FROM payments WHERE order_id = $1 AND status = 'captured';

-- name: AskRefund :exec
UPDATE orders SET status = 'refund_pending', refund_reason = sqlc.arg(reason)::text WHERE id = sqlc.arg(id);

-- name: ClaimUnsettled :one
-- A payment to ask the provider about. No other worker gets it before its next check. The
-- parentheses around OR matter: without them every open payment is due at once.
WITH due AS MATERIALIZED (
    SELECT p.id FROM payments AS p
    WHERE (p.status = 'processing' OR (p.refund_requested_at IS NOT NULL AND p.status <> 'refunded'))
      AND p.next_check_at <= sqlc.arg(now)
    ORDER BY p.next_check_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE payments SET next_check_at = sqlc.arg(next_check) FROM due WHERE payments.id = due.id
RETURNING payments.*;

-- name: ExpireOrders :exec
-- Skips orders that a payment or a webhook holds. The next round finds them.
WITH expired AS MATERIALIZED (
    SELECT o.id FROM orders AS o
    WHERE o.status = 'pending_payment' AND o.expires_at <= sqlc.arg(now)
    ORDER BY o.expires_at
    LIMIT 500
    FOR NO KEY UPDATE SKIP LOCKED
)
UPDATE orders SET status = 'cancelled' FROM expired WHERE orders.id = expired.id;
