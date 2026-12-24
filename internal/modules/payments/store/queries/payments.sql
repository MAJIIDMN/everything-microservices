-- name: CreatePayment :one
INSERT INTO payments.payments (id, order_id, amount_minor, currency, status, next_check_at, created_at, updated_at)
VALUES ($1, $2, $3, $4, 'processing', $5, sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- name: LockPayment :one
-- Every change of a payment takes this lock first, so changes of one payment take turns.
SELECT * FROM payments.payments WHERE id = $1 FOR NO KEY UPDATE;

-- name: Known :many
SELECT id FROM payments.payments WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: PaymentOfCharge :one
SELECT * FROM payments.payments WHERE provider_ref = $1;

-- name: SetCharge :exec
UPDATE payments.payments SET provider_ref = $2 WHERE id = $1;

-- name: SetPaymentStatus :exec
-- A refund keeps the reason why the attempt failed.
UPDATE payments.payments
SET status = $2, failure_code = COALESCE(sqlc.narg(failure_code), failure_code), updated_at = sqlc.arg(now)
WHERE id = $1;

-- name: RequestRefund :exec
-- The worker sends it to the provider.
UPDATE payments.payments
SET refund_requested_at = sqlc.arg(now)::timestamptz, next_check_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);

-- name: RecordEvent :execrows
-- Changes no row when the event was here before.
INSERT INTO payments.provider_events (provider_event_id, type, charge_id, payload, received_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: EventsOfCharge :many
SELECT payload FROM payments.provider_events WHERE charge_id = $1 ORDER BY received_at;

-- name: ClaimUnsettled :one
-- A payment to ask the provider about. No other worker gets it before its next check. The
-- parentheses around OR matter: without them every open payment is due at once.
WITH due AS MATERIALIZED (
    SELECT p.id FROM payments.payments AS p
    WHERE (p.status = 'processing' OR (p.refund_requested_at IS NOT NULL AND p.status <> 'refunded'))
      AND p.next_check_at <= sqlc.arg(now)
    ORDER BY p.next_check_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE payments.payments SET next_check_at = sqlc.arg(next_check) FROM due WHERE payments.id = due.id
RETURNING payments.*;

-- name: Place :one
SELECT state FROM payments.ownership;
