-- Carts.

-- name: CartItems :many
SELECT course_id FROM cart_items WHERE user_id = $1 ORDER BY added_at, course_id;

-- name: AddToCart :exec
INSERT INTO cart_items (user_id, course_id, added_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: RemoveFromCart :exec
DELETE FROM cart_items WHERE user_id = $1 AND course_id = ANY(sqlc.arg(course_ids)::uuid[]);

-- Orders.

-- name: LockLearner :exec
-- One checkout at a time per learner. There may be no row to lock yet, so the lock is a number.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 0));

-- name: OwnsAny :one
-- A course is owned from the payment until the refund is through. A refund that is pending without
-- a completion belongs to an order that could not be delivered.
SELECT EXISTS (
    SELECT FROM orders
    JOIN order_lines ON order_lines.order_id = orders.id
    WHERE orders.user_id = $1 AND order_lines.course_id = ANY(sqlc.arg(course_ids)::uuid[])
      AND (orders.status IN ('paid', 'completed')
           OR orders.status = 'refund_pending' AND orders.completed_at IS NOT NULL)
);

-- name: CreateOrder :exec
INSERT INTO orders (id, user_id, status, total_minor, currency, idempotency_key, request_hash, created_at, expires_at)
VALUES ($1, $2, 'pending_payment', $3, $4, $5, $6, $7, $8);

-- name: CreateOrderLines :exec
INSERT INTO order_lines (order_id, course_id, title, price_minor)
SELECT sqlc.arg(order_id), unnest(sqlc.arg(course_ids)::uuid[]), unnest(sqlc.arg(titles)::text[]),
       unnest(sqlc.arg(prices)::integer[]);

-- name: OrderByKey :one
SELECT * FROM orders WHERE user_id = $1 AND idempotency_key = $2;

-- name: OwnOrder :one
SELECT * FROM orders WHERE id = $1 AND user_id = $2;

-- name: OwnOrders :many
SELECT * FROM orders
WHERE user_id = $1 AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before))
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: LinesOfOrders :many
SELECT * FROM order_lines WHERE order_id = ANY(sqlc.arg(order_ids)::uuid[]) ORDER BY order_id, course_id;

-- name: LockOwnOrder :one
SELECT * FROM orders WHERE id = $1 AND user_id = $2 FOR NO KEY UPDATE;

-- name: LockOrder :one
SELECT * FROM orders WHERE id = $1 FOR NO KEY UPDATE;

-- name: StartAttempt :exec
UPDATE orders SET payment_id = sqlc.arg(payment_id)::uuid, payment_status = 'processing', payment_failure_code = NULL
WHERE id = sqlc.arg(id);

-- name: MarkPaid :exec
UPDATE orders
SET status = 'paid', payment_id = sqlc.arg(payment_id)::uuid, payment_status = 'captured', payment_failure_code = NULL
WHERE id = sqlc.arg(id);

-- name: SetAttempt :exec
-- Only the latest attempt is shown. A refund keeps the reason why the attempt failed.
UPDATE orders
SET payment_status = sqlc.arg(status)::text, payment_failure_code = COALESCE(sqlc.narg(failure_code), payment_failure_code)
WHERE id = sqlc.arg(id) AND payment_id = sqlc.arg(payment_id)::uuid;

-- name: SetOrderStatus :exec
UPDATE orders SET status = $2 WHERE id = $1;

-- name: CompleteOrder :exec
UPDATE orders SET status = 'completed', completed_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id);

-- name: AskRefund :exec
UPDATE orders SET status = 'refund_pending', refund_reason = sqlc.arg(reason)::text WHERE id = sqlc.arg(id);

-- name: ExpireOrders :many
-- Skips orders that a payment or a webhook holds. The next round finds them.
WITH expired AS MATERIALIZED (
    SELECT o.id FROM orders AS o
    WHERE o.status = 'pending_payment' AND o.expires_at <= sqlc.arg(now)
    ORDER BY o.expires_at
    LIMIT 500
    FOR NO KEY UPDATE SKIP LOCKED
)
UPDATE orders SET status = 'cancelled' FROM expired WHERE orders.id = expired.id
RETURNING orders.id;
