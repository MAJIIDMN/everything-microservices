-- name: Library :many
SELECT course_id, granted_at
FROM learning.enrolments
WHERE user_id = $1 AND status = 'active'
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (granted_at, course_id) < (sqlc.narg(after_value)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY granted_at DESC, course_id DESC
LIMIT sqlc.arg(row_limit);

-- name: CompletedLessons :many
-- Those of the given lessons that the learner has completed. An instructor may have deleted
-- others, their rows stay and count nowhere.
SELECT lesson_id FROM learning.progress WHERE user_id = $1 AND lesson_id = ANY(sqlc.arg(lesson_ids)::uuid[]);

-- name: CompleteLesson :exec
INSERT INTO learning.progress (user_id, lesson_id, completed_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ReopenLesson :exec
DELETE FROM learning.progress WHERE user_id = $1 AND lesson_id = $2;

-- name: OwnReview :many
-- No row or one.
SELECT id, rating, body, created_at, author_name FROM learning.reviews WHERE user_id = $1 AND course_id = $2;

-- name: Reviews :many
SELECT id, rating, body, created_at, author_name FROM learning.reviews
WHERE course_id = $1 AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before))
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: LockReviews :exec
-- Reviews of one course take turns, so that each average counts all of them.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(course_id)::uuid::text, 0));

-- name: CreateReview :execrows
-- Changes no row when the learner reviewed the course before.
INSERT INTO learning.reviews (id, user_id, author_name, course_id, rating, body, created_at)
VALUES ($1, $2, sqlc.arg(author_name)::text, $3, $4, $5, $6)
ON CONFLICT (user_id, course_id) DO NOTHING;

-- name: Rating :one
SELECT round(avg(rating), 2)::float8 AS average, count(*)::integer AS count FROM learning.reviews WHERE course_id = $1;
