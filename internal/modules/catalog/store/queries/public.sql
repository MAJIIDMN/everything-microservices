-- What the other modules ask for, and what their events change.

-- name: CoursesByID :many
SELECT * FROM catalog.course_cards WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: LessonIDs :many
SELECT id, course_id FROM catalog.lessons WHERE course_id = ANY(sqlc.arg(course_ids)::uuid[]);

-- name: CourseExists :one
SELECT EXISTS (SELECT FROM catalog.courses WHERE id = $1);

-- name: SetRating :execrows
-- Reviews are never deleted, so a lower count is old news.
UPDATE catalog.courses SET rating_avg = sqlc.arg(rating_avg)::numeric, rating_count = sqlc.arg(rating_count)
WHERE id = sqlc.arg(id) AND rating_count < sqlc.arg(rating_count);

-- name: AddSales :exec
-- In the order of the ids, so that two transactions cannot wait for each other.
WITH locked AS MATERIALIZED (
    SELECT c.id FROM catalog.courses AS c WHERE c.id = ANY(sqlc.arg(course_ids)::uuid[]) ORDER BY c.id FOR NO KEY UPDATE
)
UPDATE catalog.courses SET sales = courses.sales + sqlc.arg(change) FROM locked WHERE courses.id = locked.id;
