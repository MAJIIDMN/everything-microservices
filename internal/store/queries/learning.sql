-- name: Library :many
SELECT courses.id, courses.slug, courses.title, enrolments.granted_at,
       (SELECT count(*) FROM lessons WHERE lessons.course_id = courses.id) AS total_lessons,
       (SELECT count(*) FROM lessons JOIN progress ON progress.lesson_id = lessons.id
        WHERE lessons.course_id = courses.id AND progress.user_id = enrolments.user_id) AS completed_lessons
FROM enrolments
JOIN courses ON courses.id = enrolments.course_id
WHERE enrolments.user_id = $1 AND enrolments.status = 'active'
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (enrolments.granted_at, enrolments.course_id) < (sqlc.narg(after_value)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY enrolments.granted_at DESC, enrolments.course_id DESC
LIMIT sqlc.arg(row_limit);

-- name: CourseTitle :one
SELECT title FROM courses WHERE id = $1;

-- name: CompletedLessons :many
SELECT progress.lesson_id
FROM progress
JOIN lessons ON lessons.id = progress.lesson_id
WHERE progress.user_id = $1 AND lessons.course_id = $2;

-- name: CourseProgress :one
SELECT count(*) AS total_lessons, count(progress.lesson_id) AS completed_lessons
FROM lessons
LEFT JOIN progress ON progress.lesson_id = lessons.id AND progress.user_id = $1
WHERE lessons.course_id = $2;

-- name: HasLesson :one
SELECT EXISTS (SELECT FROM lessons WHERE id = $1 AND course_id = $2);

-- name: CompleteLesson :exec
INSERT INTO progress (user_id, lesson_id, completed_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ReopenLesson :exec
DELETE FROM progress WHERE user_id = $1 AND lesson_id = $2;

-- name: OwnReview :many
-- No row or one.
SELECT reviews.id, reviews.rating, reviews.body, reviews.created_at, users.display_name AS author_name
FROM reviews
JOIN users ON users.id = reviews.user_id
WHERE reviews.user_id = $1 AND reviews.course_id = $2;

-- name: Reviews :many
SELECT reviews.id, reviews.rating, reviews.body, reviews.created_at, users.display_name AS author_name
FROM reviews
JOIN users ON users.id = reviews.user_id
WHERE reviews.course_id = $1 AND (sqlc.narg(before)::uuid IS NULL OR reviews.id < sqlc.narg(before))
ORDER BY reviews.id DESC
LIMIT sqlc.arg(row_limit);

-- name: CreateReview :execrows
-- Changes no row when the learner reviewed the course before.
INSERT INTO reviews (id, user_id, course_id, rating, body, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, course_id) DO NOTHING;

-- name: UpdateRating :exec
UPDATE courses
SET (rating_avg, rating_count) = (SELECT round(avg(rating), 2), count(*) FROM reviews WHERE reviews.course_id = courses.id)
WHERE courses.id = $1;
