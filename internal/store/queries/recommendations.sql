-- name: OwnedCourses :many
SELECT course_id FROM enrolments WHERE user_id = $1 AND status = 'active';

-- name: BoughtTogether :many
-- What completed orders hold next to these courses, the most frequent first.
SELECT course_cards.*
FROM course_cards
JOIN (
    SELECT other.course_id, count(*) AS times
    FROM order_lines AS here
    JOIN orders ON orders.id = here.order_id AND orders.status = 'completed'
    JOIN order_lines AS other ON other.order_id = here.order_id
    WHERE here.course_id = ANY(sqlc.arg(course_ids)::uuid[]) AND other.course_id <> ALL(sqlc.arg(hidden)::uuid[])
    GROUP BY other.course_id
) AS pairs ON pairs.course_id = course_cards.id
WHERE course_cards.status = 'published'
ORDER BY pairs.times DESC, course_cards.id
LIMIT sqlc.arg(row_limit);

-- name: PopularCourses :many
SELECT * FROM course_cards
WHERE status = 'published' AND id <> ALL(sqlc.arg(hidden)::uuid[])
ORDER BY sales DESC, published_at DESC, id DESC
LIMIT sqlc.arg(row_limit);
