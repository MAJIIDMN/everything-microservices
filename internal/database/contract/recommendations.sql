-- Recommendations has left the core for good. `market retire recommendations` runs this file, and
-- nothing else does.
--
-- Its tables were a copy of what catalog and learning know. Views take their place, so that a service
-- that loses its database can still get a new copy, and `market audit` can still compare. They are
-- slow, and only these two commands of an operator read them.

DROP TABLE recommendations.courses, recommendations.purchases, recommendations.inbox;

-- An enrolment names the last order only. An earlier one was paid back and counts nowhere.
CREATE VIEW recommendations.purchases AS
SELECT order_id, course_id, user_id, status = 'revoked' AS revoked FROM learning.enrolments;

-- Sales and ratings come from learning and not from the columns of catalog, which an event may not
-- have reached yet. The list below calls that event handled.
CREATE VIEW recommendations.courses AS
SELECT courses.id, courses.slug, courses.title, courses.summary, categories.slug AS category, courses.level,
       courses.price_minor, courses.currency, courses.status, courses.instructor_name, courses.published_at, courses.version,
       (SELECT avg(rating) FROM learning.reviews WHERE course_id = courses.id)::numeric(3, 2) AS rating_avg,
       (SELECT count(*) FROM learning.reviews WHERE course_id = courses.id)::integer AS rating_count,
       coalesce(sold.number, 0)::integer AS sales
FROM catalog.courses
JOIN catalog.categories ON categories.id = courses.category_id
LEFT JOIN (SELECT course_id, count(*) AS number FROM learning.enrolments WHERE status = 'active' GROUP BY course_id) AS sold
    ON sold.course_id = courses.id
WHERE courses.status <> 'draft';

-- An event is written together with its change. So the rows above contain every event of this moment.
CREATE VIEW recommendations.inbox AS
SELECT id AS event_id, occurred_at AS processed_at FROM catalog.outbox
UNION ALL SELECT id, occurred_at FROM learning.outbox;
