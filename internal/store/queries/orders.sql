-- name: CourseStatus :one
SELECT status FROM courses WHERE id = $1;

-- name: CartCourses :many
SELECT course_cards.*
FROM course_cards
JOIN cart_items ON cart_items.course_id = course_cards.id
WHERE cart_items.user_id = $1
ORDER BY cart_items.added_at, cart_items.course_id;

-- name: AddToCart :exec
INSERT INTO cart_items (user_id, course_id, added_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: RemoveFromCart :exec
DELETE FROM cart_items WHERE user_id = $1 AND course_id = ANY(sqlc.arg(course_ids)::uuid[]);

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
