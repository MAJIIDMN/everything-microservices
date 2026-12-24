-- name: LockLearner :exec
-- Two paid orders of one learner take turns, so the second one sees what the first one granted.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 0));

-- name: LockPayment :exec
-- The order that a payment paid and the refund of that payment take turns.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(payment_id)::uuid::text, 0));

-- name: IsRefunded :one
SELECT EXISTS (SELECT FROM learning.refunded_payments WHERE payment_id = $1);

-- name: NoteRefund :exec
INSERT INTO learning.refunded_payments (payment_id) VALUES ($1) ON CONFLICT DO NOTHING;

-- name: OwnsAny :one
SELECT EXISTS (
    SELECT FROM learning.enrolments
    WHERE user_id = $1 AND status = 'active' AND course_id = ANY(sqlc.arg(course_ids)::uuid[])
);

-- name: Enrol :exec
-- A learner who gave a course back and buys it again has a row already.
INSERT INTO learning.enrolments (user_id, course_id, order_id, payment_id, status, granted_at)
SELECT sqlc.arg(user_id), unnest(sqlc.arg(course_ids)::uuid[]), sqlc.arg(order_id), sqlc.arg(payment_id), 'active', sqlc.arg(now)
ON CONFLICT (user_id, course_id) DO UPDATE
SET order_id = excluded.order_id, payment_id = excluded.payment_id, status = 'active', granted_at = excluded.granted_at;

-- name: RevokeEnrolments :many
UPDATE learning.enrolments SET status = 'revoked' WHERE payment_id = sqlc.arg(payment_id)::uuid AND status = 'active'
RETURNING user_id, order_id, course_id;
