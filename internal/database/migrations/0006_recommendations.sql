-- The best sellers. "Bought together" uses ix_order_lines_course_id_order_id.

CREATE INDEX ix_courses_popular ON courses (sales, published_at, id) WHERE status = 'published';
