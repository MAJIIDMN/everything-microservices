-- name: OwnedCourses :many
SELECT course_id FROM recommendations.purchases WHERE user_id = $1 AND NOT revoked;

-- name: BoughtTogether :many
-- What orders hold next to these courses, the most frequent first.
SELECT courses.*
FROM recommendations.courses
JOIN (
    SELECT other.course_id, count(*) AS times
    FROM recommendations.purchases AS here
    JOIN recommendations.purchases AS other ON other.order_id = here.order_id
    WHERE here.course_id = ANY(sqlc.arg(course_ids)::uuid[]) AND other.course_id <> ALL(sqlc.arg(hidden)::uuid[])
      AND NOT here.revoked AND NOT other.revoked
    GROUP BY other.course_id
) AS pairs ON pairs.course_id = courses.id
WHERE courses.status = 'published'
ORDER BY pairs.times DESC, courses.id
LIMIT sqlc.arg(row_limit);

-- name: PopularCourses :many
SELECT * FROM recommendations.courses
WHERE status = 'published' AND id <> ALL(sqlc.arg(hidden)::uuid[])
ORDER BY sales DESC, published_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- What the events change.

-- name: SaveCourse :exec
-- News that is older than the copy changes nothing.
INSERT INTO recommendations.courses (id, slug, title, summary, category, level, price_minor, currency, status,
                                     instructor_name, published_at, version)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (id) DO UPDATE
SET slug = excluded.slug, title = excluded.title, summary = excluded.summary, category = excluded.category,
    level = excluded.level, price_minor = excluded.price_minor, currency = excluded.currency,
    status = excluded.status, instructor_name = excluded.instructor_name, published_at = excluded.published_at,
    version = excluded.version
WHERE courses.version < excluded.version;

-- name: LockCourses :many
-- In the order of the ids, so that two transactions cannot wait for each other.
SELECT id FROM recommendations.courses WHERE id = ANY(sqlc.arg(course_ids)::uuid[]) ORDER BY id FOR NO KEY UPDATE;

-- name: SetRating :exec
-- Reviews are never deleted, so a lower count is old news.
UPDATE recommendations.courses SET rating_avg = sqlc.arg(rating_avg)::numeric, rating_count = sqlc.arg(rating_count)
WHERE id = sqlc.arg(id) AND rating_count < sqlc.arg(rating_count);

-- name: AddPurchases :many
-- Returns the courses that are new. A purchase that was revoked before its grant arrived stays so.
INSERT INTO recommendations.purchases (order_id, user_id, course_id, revoked)
SELECT sqlc.arg(order_id), sqlc.arg(user_id), unnest(sqlc.arg(course_ids)::uuid[]), false
ON CONFLICT DO NOTHING
RETURNING course_id;

-- name: RevokePurchases :many
-- Returns the courses that counted until now.
UPDATE recommendations.purchases SET revoked = true WHERE order_id = $1 AND NOT revoked
RETURNING course_id;

-- name: NoteRevoked :exec
-- For a grant that is still on its way.
INSERT INTO recommendations.purchases (order_id, user_id, course_id, revoked)
SELECT sqlc.arg(order_id), sqlc.arg(user_id), unnest(sqlc.arg(course_ids)::uuid[]), true
ON CONFLICT DO NOTHING;

-- name: AddSales :exec
UPDATE recommendations.courses SET sales = sales + sqlc.arg(change) WHERE id = ANY(sqlc.arg(course_ids)::uuid[]);

-- name: HasTables :one
SELECT EXISTS (SELECT FROM pg_catalog.pg_tables WHERE schemaname = 'recommendations' AND tablename = 'inbox');
