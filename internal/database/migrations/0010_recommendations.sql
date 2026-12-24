-- The data of recommendations: what a list shows of each public course, and who bought what. From
-- stage 2 on events fill both. Until then triggers copy what stage 1 writes, see 0007.

CREATE TABLE recommendations.courses (
    id              uuid PRIMARY KEY,
    slug            text NOT NULL,
    title           text NOT NULL,
    summary         text NOT NULL,
    category        text NOT NULL,
    level           text NOT NULL,
    price_minor     integer NOT NULL,
    currency        text NOT NULL,
    status          text NOT NULL,
    instructor_name text NOT NULL,
    published_at    timestamptz NOT NULL,
    version         integer NOT NULL, -- of the course, so that older news is ignored
    rating_avg      numeric(3, 2),
    rating_count    integer NOT NULL DEFAULT 0,
    sales           integer NOT NULL DEFAULT 0
);
CREATE INDEX ix_courses_popular ON recommendations.courses (sales, published_at, id) WHERE status = 'published';

CREATE TABLE recommendations.purchases (
    order_id  uuid NOT NULL,
    course_id uuid NOT NULL,
    user_id   uuid NOT NULL,
    revoked   boolean NOT NULL, -- paid back
    PRIMARY KEY (order_id, course_id)
);
CREATE INDEX ix_purchases_course_id_order_id ON recommendations.purchases (course_id, order_id);
CREATE INDEX ix_purchases_user_id ON recommendations.purchases (user_id);

CREATE FUNCTION public.stage1_course_copy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO recommendations.courses
    VALUES (NEW.id, NEW.slug, NEW.title, NEW.summary, (SELECT slug FROM catalog.categories WHERE id = NEW.category_id),
            NEW.level, NEW.price_minor, NEW.currency, NEW.status, NEW.instructor_name, NEW.published_at, NEW.version,
            NEW.rating_avg, NEW.rating_count, NEW.sales)
    ON CONFLICT (id) DO UPDATE
    SET slug = excluded.slug, title = excluded.title, summary = excluded.summary, category = excluded.category,
        level = excluded.level, price_minor = excluded.price_minor, currency = excluded.currency,
        status = excluded.status, instructor_name = excluded.instructor_name, published_at = excluded.published_at,
        version = excluded.version, rating_avg = excluded.rating_avg, rating_count = excluded.rating_count,
        sales = excluded.sales;
    RETURN NULL;
END $$;
CREATE TRIGGER stage1_course_copy AFTER INSERT OR UPDATE ON catalog.courses
    FOR EACH ROW WHEN (current_user = session_user AND NEW.status <> 'draft') EXECUTE FUNCTION public.stage1_course_copy();

CREATE FUNCTION public.stage1_purchase_copy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO recommendations.purchases (order_id, course_id, user_id, revoked)
    VALUES (NEW.order_id, NEW.course_id, NEW.user_id, NEW.status = 'revoked')
    ON CONFLICT (order_id, course_id) DO UPDATE SET revoked = excluded.revoked;
    RETURN NULL;
END $$;
CREATE TRIGGER stage1_purchase_copy AFTER INSERT OR UPDATE ON learning.enrolments
    FOR EACH ROW WHEN (current_user = session_user) EXECUTE FUNCTION public.stage1_purchase_copy();
