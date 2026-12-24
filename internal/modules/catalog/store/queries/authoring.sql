-- name: CategoryID :one
SELECT id FROM catalog.categories WHERE slug = $1;

-- name: OwnCourses :many
SELECT courses.id, courses.slug, courses.status, courses.version, courses.title, courses.summary,
       courses.description, categories.slug AS category, courses.level, courses.price_minor,
       courses.currency, courses.sales, courses.updated_at
FROM catalog.courses
JOIN catalog.categories ON categories.id = courses.category_id
WHERE courses.instructor_id = $1
  AND (sqlc.narg(before)::uuid IS NULL OR courses.id < sqlc.narg(before))
ORDER BY courses.id DESC
LIMIT sqlc.arg(row_limit);

-- name: OwnCourse :one
SELECT courses.id, courses.slug, courses.status, courses.version, courses.title, courses.summary,
       courses.description, categories.slug AS category, courses.level, courses.price_minor,
       courses.currency, courses.sales, courses.updated_at
FROM catalog.courses
JOIN catalog.categories ON categories.id = courses.category_id
WHERE courses.id = $1 AND courses.instructor_id = $2;

-- name: LockOwnCourse :one
-- Two editors of one course take turns. NO KEY UPDATE does not block readers or new orders.
SELECT id FROM catalog.courses WHERE id = $1 AND instructor_id = $2 FOR NO KEY UPDATE;

-- name: LessonsOfCourses :many
SELECT * FROM catalog.lessons WHERE course_id = ANY(sqlc.arg(course_ids)::uuid[]) ORDER BY course_id, position;

-- name: LessonBytes :many
-- How much text the lessons of these courses hold. It does not load any of it.
SELECT course_id, sum(octet_length(body))::bigint AS bytes FROM catalog.lessons
WHERE course_id = ANY(sqlc.arg(course_ids)::uuid[])
GROUP BY course_id;

-- name: CreateCourse :exec
INSERT INTO catalog.courses (id, slug, instructor_id, instructor_name, category_id, title, summary, description, level,
                     price_minor, currency, status, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'draft', $12);

-- name: UpdateCourse :exec
UPDATE catalog.courses
SET category_id = $2, title = $3, summary = $4, description = $5, level = $6, price_minor = $7,
    updated_at = $8, version = version + 1
WHERE id = $1;

-- name: PublishCourse :exec
UPDATE catalog.courses
SET status = 'published', published_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now), version = version + 1
WHERE id = sqlc.arg(id);

-- name: WithdrawCourse :exec
UPDATE catalog.courses
SET status = 'withdrawn', updated_at = sqlc.arg(now), version = version + 1
WHERE id = sqlc.arg(id);

-- name: DeleteOtherLessons :exec
DELETE FROM catalog.lessons WHERE course_id = $1 AND id <> ALL(sqlc.arg(kept)::uuid[]);

-- name: SaveLessons :exec
-- A lesson that exists keeps its row, and with it the progress of the learners.
INSERT INTO catalog.lessons (id, course_id, position, title, body, duration_s)
SELECT unnest(sqlc.arg(ids)::uuid[]), sqlc.arg(course_id), unnest(sqlc.arg(positions)::integer[]),
       unnest(sqlc.arg(titles)::text[]), unnest(sqlc.arg(bodies)::text[]), unnest(sqlc.arg(durations)::integer[])
ON CONFLICT (id) DO UPDATE
SET position = excluded.position, title = excluded.title, body = excluded.body, duration_s = excluded.duration_s;
