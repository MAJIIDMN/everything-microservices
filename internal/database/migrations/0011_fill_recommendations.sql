-- The rows from before 0010. What a trigger copied in the meantime is newer and stays.

INSERT INTO recommendations.courses
SELECT courses.id, courses.slug, courses.title, courses.summary, categories.slug, courses.level, courses.price_minor,
       courses.currency, courses.status, courses.instructor_name, courses.published_at, courses.version,
       courses.rating_avg, courses.rating_count, courses.sales
FROM catalog.courses JOIN catalog.categories ON categories.id = courses.category_id
WHERE courses.status <> 'draft'
ON CONFLICT DO NOTHING;

-- An enrolment names the last order only. An earlier one was paid back and counts nowhere.
INSERT INTO recommendations.purchases (order_id, course_id, user_id, revoked)
SELECT order_id, course_id, user_id, status = 'revoked' FROM learning.enrolments
ON CONFLICT DO NOTHING;
