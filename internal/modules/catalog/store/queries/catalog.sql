-- name: Categories :many
SELECT slug, name FROM catalog.categories ORDER BY name;

-- The public list has one query for each order, because an ORDER BY cannot be a parameter. A
-- filter that is NULL does not count. A page starts after the last row of the page before it:
-- the pair of sort value and id is unique, so equal values neither repeat nor disappear.

-- name: CoursesByNewest :many
SELECT * FROM catalog.course_cards
WHERE status = 'published'
  AND (sqlc.narg(category)::text IS NULL
       OR course_cards.category_id = (SELECT categories.id FROM catalog.categories WHERE categories.slug = sqlc.narg(category)))
  AND (sqlc.narg(level)::text IS NULL OR course_cards.level = sqlc.narg(level))
  AND course_cards.price_minor <= sqlc.arg(max_price)
  AND (sqlc.narg(q)::text IS NULL OR course_cards.id IN (
       SELECT courses.id FROM catalog.courses WHERE courses.search @@ websearch_to_tsquery('english', sqlc.narg(q))))
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (published_at, id) < (sqlc.narg(after_value)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY published_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: CoursesByRating :many
SELECT * FROM catalog.course_cards
WHERE status = 'published'
  AND (sqlc.narg(category)::text IS NULL
       OR course_cards.category_id = (SELECT categories.id FROM catalog.categories WHERE categories.slug = sqlc.narg(category)))
  AND (sqlc.narg(level)::text IS NULL OR course_cards.level = sqlc.narg(level))
  AND course_cards.price_minor <= sqlc.arg(max_price)
  AND (sqlc.narg(q)::text IS NULL OR course_cards.id IN (
       SELECT courses.id FROM catalog.courses WHERE courses.search @@ websearch_to_tsquery('english', sqlc.narg(q))))
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (COALESCE(rating_avg, 0), id) < (sqlc.narg(after_value)::numeric, sqlc.narg(after_id)::uuid))
ORDER BY COALESCE(rating_avg, 0) DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: CoursesByPriceUp :many
SELECT * FROM catalog.course_cards
WHERE status = 'published'
  AND (sqlc.narg(category)::text IS NULL
       OR course_cards.category_id = (SELECT categories.id FROM catalog.categories WHERE categories.slug = sqlc.narg(category)))
  AND (sqlc.narg(level)::text IS NULL OR course_cards.level = sqlc.narg(level))
  AND course_cards.price_minor <= sqlc.arg(max_price)
  AND (sqlc.narg(q)::text IS NULL OR course_cards.id IN (
       SELECT courses.id FROM catalog.courses WHERE courses.search @@ websearch_to_tsquery('english', sqlc.narg(q))))
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (price_minor, id) > (sqlc.narg(after_value)::integer, sqlc.narg(after_id)::uuid))
ORDER BY price_minor, id
LIMIT sqlc.arg(row_limit);

-- name: CoursesByPriceDown :many
SELECT * FROM catalog.course_cards
WHERE status = 'published'
  AND (sqlc.narg(category)::text IS NULL
       OR course_cards.category_id = (SELECT categories.id FROM catalog.categories WHERE categories.slug = sqlc.narg(category)))
  AND (sqlc.narg(level)::text IS NULL OR course_cards.level = sqlc.narg(level))
  AND course_cards.price_minor <= sqlc.arg(max_price)
  AND (sqlc.narg(q)::text IS NULL OR course_cards.id IN (
       SELECT courses.id FROM catalog.courses WHERE courses.search @@ websearch_to_tsquery('english', sqlc.narg(q))))
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (price_minor, id) < (sqlc.narg(after_value)::integer, sqlc.narg(after_id)::uuid))
ORDER BY price_minor DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: CoursesByRelevance :many
SELECT sqlc.embed(cards), ts_rank(courses.search, query)::float8 AS rank
FROM catalog.courses
JOIN catalog.course_cards AS cards ON cards.id = courses.id
CROSS JOIN websearch_to_tsquery('english', sqlc.arg(q)) AS query
WHERE courses.search @@ query
  AND courses.status = 'published'
  AND (sqlc.narg(category)::text IS NULL OR cards.category = sqlc.narg(category))
  AND (sqlc.narg(level)::text IS NULL OR courses.level = sqlc.narg(level))
  AND courses.price_minor <= sqlc.arg(max_price)
  AND (sqlc.narg(after_id)::uuid IS NULL
       OR (ts_rank(courses.search, query)::float8, courses.id) < (sqlc.narg(after_value)::float8, sqlc.narg(after_id)::uuid))
ORDER BY rank DESC, courses.id DESC
LIMIT sqlc.arg(row_limit);

-- name: PublishedCourse :one
SELECT sqlc.embed(cards), courses.description
FROM catalog.course_cards AS cards
JOIN catalog.courses ON courses.id = cards.id
WHERE cards.slug = $1 AND cards.status = 'published';

-- name: LessonOutlines :many
SELECT id, position, title, duration_s FROM catalog.lessons WHERE course_id = $1 ORDER BY position;
