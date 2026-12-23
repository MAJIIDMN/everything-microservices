-- name: OwnsAny :one
SELECT EXISTS (
    SELECT FROM enrolments
    WHERE user_id = $1 AND status = 'active' AND course_id = ANY(sqlc.arg(course_ids)::uuid[])
);

-- name: LockCourses :many
-- In the order of their ids, so that two transactions cannot wait for each other.
SELECT id, status FROM courses WHERE id = ANY(sqlc.arg(course_ids)::uuid[]) ORDER BY id FOR NO KEY UPDATE;

-- name: Enrol :exec
-- A learner who gave a course back and buys it again has a row already.
INSERT INTO enrolments (user_id, course_id, order_id, status, granted_at)
SELECT sqlc.arg(user_id), unnest(sqlc.arg(course_ids)::uuid[]), sqlc.arg(order_id), 'active', sqlc.arg(now)
ON CONFLICT (user_id, course_id) DO UPDATE
SET order_id = excluded.order_id, status = 'active', granted_at = excluded.granted_at;

-- name: RevokeEnrolments :many
UPDATE enrolments SET status = 'revoked' WHERE order_id = $1 AND status = 'active' RETURNING course_id;

-- name: AddSales :exec
UPDATE courses SET sales = sales + sqlc.arg(change) WHERE id = ANY(sqlc.arg(course_ids)::uuid[]);
