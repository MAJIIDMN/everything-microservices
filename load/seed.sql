-- The rows of every measurement: 5,000 courses, 50,000 users and 200,000 orders in the tables of stage 1.
-- The migrations of the later stages turn them into theirs, so all stages start with the same data.
--
-- Everything follows from the number of a row. md5 stands for chance, so a second run makes the same
-- rows, byte for byte. Users 1 to 50 teach, the others learn.
--
-- The password of every account is "load-test-only". The accounts exist on this computer alone.
BEGIN;
SET LOCAL jit = off;
TRUNCATE users, courses, orders, provider_events CASCADE;

-- An id like that of the application, UUIDv7, which sorts by time.
CREATE FUNCTION pg_temp.id_of(kind text, n bigint, at timestamptz) RETURNS uuid LANGUAGE sql IMMUTABLE AS $$
    SELECT (lpad(to_hex((extract(epoch FROM at) * 1000)::bigint), 12, '0')
        || '7' || substr(md5(kind || n), 1, 3) || '8' || substr(md5(kind || n), 4, 15))::uuid $$;
-- A number from 0 up to 1.
CREATE FUNCTION pg_temp.chance(kind text, n bigint) RETURNS float8 LANGUAGE sql IMMUTABLE AS $$
    SELECT ('x' || substr(md5(kind || n), 1, 8))::bit(32)::bigint / 4294967296.0::float8 $$;

CREATE TEMPORARY TABLE person ON COMMIT DROP AS
SELECT n, at, pg_temp.id_of('user', n, at) AS id
FROM generate_series(1, 50000) AS n, LATERAL (SELECT timestamptz '2025-01-01Z' + n * interval '5 minutes' AS at) AS t;
INSERT INTO users (id, email, password_hash, display_name, role, created_at)
SELECT id, 'user' || n || '@load.example.com',
    '$argon2id$v=19$m=19456,t=2,p=1$PJyYHW8ssbawYBEeZd6riQ$TSaj1BobROVbfqtR7H6xavBc0sH6WUrMQ2yXJP5beHY',
    'Person ' || n, CASE WHEN n <= 50 THEN 'instructor' ELSE 'learner' END, at
FROM person;

CREATE TEMPORARY TABLE course ON COMMIT DROP AS
SELECT n, at, pg_temp.id_of('course', n, at) AS id, 1 + n % 50 AS teacher,
    (ARRAY['Bread', 'Knots', 'Maps', 'Spanish', 'Guitar', 'Python', 'Budgets', 'Logos', 'Portraits', 'Gardens'])[1 + n % 10]
        || ' ' || (ARRAY['from scratch', 'in a weekend', 'for beginners', 'step by step', 'without fear', 'in practice', 'by example'])[1 + n % 7]
        || ' ' || n AS title,
    900 + 100 * floor(90 * pg_temp.chance('price', n))::integer AS price
FROM generate_series(1, 5000) AS n, LATERAL (SELECT timestamptz '2025-07-01Z' + n * interval '20 minutes' AS at) AS t;
INSERT INTO courses (id, slug, instructor_id, category_id, title, summary, description, level, price_minor, currency, status, published_at, updated_at)
SELECT course.id, 'load-course-' || course.n, person.id, 1 + course.n % 8, title,
    'What to know about ' || lower(title) || ', in eight short lessons.', repeat('A paragraph about ' || lower(title) || '. ', 20),
    (ARRAY['beginner', 'intermediate', 'advanced'])[1 + course.n % 3], price, 'USD', 'published', course.at, course.at
FROM course JOIN person ON person.n = teacher;
INSERT INTO lessons (id, course_id, position, title, body, duration_s)
SELECT pg_temp.id_of('lesson', n * 10 + place, at), id, place, 'Lesson ' || place, repeat('One more sentence. ', 40), 300 + 60 * place
FROM course, generate_series(1, 8) AS place;

-- Who owns what. A few courses sell a lot and most sell little, as in a real shop. Each learner draws
-- twelve times, and what comes twice counts once.
CREATE TEMPORARY TABLE owned ON COMMIT DROP AS
SELECT learner, course, row_number() OVER (PARTITION BY learner ORDER BY draw) AS place
FROM (SELECT learner, 1 + floor(5000 * power(pg_temp.chance('draw', learner * 100 + draw), 2))::integer AS course, min(draw) AS draw
      FROM generate_series(51, 50000) AS learner, generate_series(1, 12) AS draw GROUP BY 1, 2) AS drawn;

-- Each learner has four orders, and the first 200 have a fifth. Every third order has a second course.
CREATE TEMPORARY TABLE bought ON COMMIT DROP AS
SELECT n, 51 + (n - 1) % 49950 AS learner, 1 + (n - 1) / 49950 AS place,
    timestamptz '2025-10-01Z' + n * interval '2 minutes' AS at
FROM generate_series(1, 200000) AS n;
CREATE TEMPORARY TABLE line ON COMMIT DROP AS
SELECT bought.n, course.n AS course, course.id AS course_id, title, price
FROM bought
JOIN owned ON owned.learner = bought.learner AND (owned.place = bought.place OR bought.n % 3 = 0 AND owned.place = bought.place + 5)
JOIN course ON course.n = owned.course;

INSERT INTO orders (id, user_id, status, total_minor, currency, idempotency_key, request_hash, created_at, expires_at, completed_at)
SELECT pg_temp.id_of('order', bought.n, bought.at), person.id, 'completed', total, 'USD', md5('key' || bought.n)::uuid, decode(md5('request' || bought.n), 'hex'),
    bought.at, bought.at + interval '30 minutes', bought.at + interval '1 minute'
FROM bought JOIN person ON person.n = learner JOIN (SELECT n, sum(price) AS total FROM line GROUP BY n) AS sums ON sums.n = bought.n;
INSERT INTO order_lines (order_id, course_id, title, price_minor)
SELECT pg_temp.id_of('order', n, at), course_id, title, price FROM line JOIN bought USING (n);
-- Nobody asks the provider about these payments again: it has never heard of them.
INSERT INTO payments (id, order_id, amount_minor, currency, status, provider_ref, next_check_at, created_at, updated_at)
SELECT pg_temp.id_of('payment', n, at), pg_temp.id_of('order', n, at), total, 'USD', 'captured', 'ch_load_' || n, '2100-01-01Z', at, at + interval '1 minute'
FROM bought JOIN (SELECT n, sum(price) AS total FROM line GROUP BY n) AS sums USING (n);
INSERT INTO enrolments (user_id, course_id, order_id, status, granted_at)
SELECT person.id, course_id, pg_temp.id_of('order', bought.n, bought.at), 'active', bought.at + interval '1 minute'
FROM line JOIN bought USING (n) JOIN person ON person.n = learner;
-- Every fifth owner has written a review.
INSERT INTO reviews (id, user_id, course_id, rating, body, created_at)
SELECT pg_temp.id_of('review', learner * 10000::bigint + course, bought.at), person.id, course_id,
    1 + floor(5 * sqrt(pg_temp.chance('rating', learner * 10000::bigint + course)))::integer, 'Clear and to the point.', bought.at + interval '1 day'
FROM line JOIN bought USING (n) JOIN person ON person.n = learner
WHERE pg_temp.chance('reviews', learner * 10000::bigint + course) < 0.2;

UPDATE courses SET sales = coalesce(sold, 0), rating_count = coalesce(reviewed, 0), rating_avg = average
FROM course AS made
LEFT JOIN (SELECT course_id, count(*) AS sold FROM enrolments GROUP BY 1) AS sales ON sales.course_id = made.id
LEFT JOIN (SELECT course_id, count(*) AS reviewed, round(avg(rating), 2) AS average FROM reviews GROUP BY 1) AS ratings ON ratings.course_id = made.id
WHERE courses.id = made.id;

DO $$
BEGIN
    IF (SELECT (SELECT count(*) FROM users) <> 50000 OR (SELECT count(*) FROM courses) <> 5000 OR (SELECT count(*) FROM orders) <> 200000
        OR (SELECT count(*) FROM payments) <> 200000 OR (SELECT count(DISTINCT order_id) FROM order_lines) <> 200000) THEN
        RAISE EXCEPTION 'the rows do not add up';
    END IF;
END $$;
COMMIT;
VACUUM ANALYZE;
