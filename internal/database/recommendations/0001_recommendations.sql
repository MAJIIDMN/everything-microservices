-- The database of the recommendations service. Its tables are those of the module in the core, so the
-- same queries work in both places. A test compares the two.

CREATE SCHEMA recommendations;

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

CREATE TABLE recommendations.inbox (
    event_id     uuid PRIMARY KEY,
    processed_at timestamptz NOT NULL
);

-- Holds a row once the copy from the core is complete. Until then the service leaves all events at
-- the broker. They would not fit: a sale comes before the course that the copy would have brought.
CREATE TABLE recommendations.filled (
    only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    at       timestamptz NOT NULL DEFAULT now()
);

-- Roles belong to the whole server, so it may exist.
DO $$
BEGIN
    BEGIN
        CREATE ROLE market_recommendations NOLOGIN;
    EXCEPTION WHEN duplicate_object OR unique_violation THEN
        NULL;
    END;
    IF NOT pg_has_role(current_user, 'market_recommendations', 'SET') THEN
        EXECUTE 'GRANT market_recommendations TO CURRENT_USER';
    END IF;
END $$;
GRANT USAGE ON SCHEMA recommendations TO market_recommendations;
GRANT SELECT, INSERT, UPDATE, DELETE ON recommendations.courses, recommendations.purchases, recommendations.inbox TO market_recommendations;
GRANT SELECT ON recommendations.filled TO market_recommendations;
