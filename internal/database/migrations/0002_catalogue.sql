-- Categories, courses and lessons.

CREATE TABLE categories (
    id   integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slug text NOT NULL CONSTRAINT uq_categories_slug UNIQUE,
    name text NOT NULL
);
INSERT INTO categories (slug, name) VALUES
    ('business', 'Business'),
    ('data-science', 'Data science'),
    ('design', 'Design'),
    ('languages', 'Languages'),
    ('marketing', 'Marketing'),
    ('music', 'Music'),
    ('photography', 'Photography'),
    ('programming', 'Programming');

CREATE TABLE courses (
    id            uuid PRIMARY KEY,
    slug          text NOT NULL CONSTRAINT uq_courses_slug UNIQUE,
    instructor_id uuid NOT NULL REFERENCES users (id),
    category_id   integer NOT NULL REFERENCES categories (id),
    title         text NOT NULL,
    summary       text NOT NULL,
    description   text NOT NULL,
    level         text NOT NULL,
    price_minor   integer NOT NULL,
    currency      text NOT NULL,
    status        text NOT NULL,
    rating_avg    numeric(3, 2),
    rating_count  integer NOT NULL DEFAULT 0,
    sales         integer NOT NULL DEFAULT 0, -- completed orders that were not refunded
    published_at  timestamptz,
    updated_at    timestamptz NOT NULL,
    version       integer NOT NULL DEFAULT 1,
    search        tsvector NOT NULL GENERATED ALWAYS AS (
        setweight(to_tsvector('english', title), 'A') || setweight(to_tsvector('english', summary), 'B')
    ) STORED,
    CONSTRAINT ck_courses_price CHECK (price_minor >= 0),
    CONSTRAINT ck_courses_sales CHECK (sales >= 0),
    CONSTRAINT ck_courses_level CHECK (level IN ('beginner', 'intermediate', 'advanced')),
    CONSTRAINT ck_courses_status CHECK (status IN ('draft', 'published', 'withdrawn')),
    CONSTRAINT ck_courses_date CHECK (status = 'draft' OR published_at IS NOT NULL)
);
CREATE INDEX ix_courses_instructor_id_id ON courses (instructor_id, id);
CREATE INDEX ix_courses_search ON courses USING gin (search);
-- One index for each order of the public list. The id makes the order unique.
CREATE INDEX ix_courses_newest ON courses (published_at, id) WHERE status = 'published';
CREATE INDEX ix_courses_category ON courses (category_id, published_at, id) WHERE status = 'published';
CREATE INDEX ix_courses_price ON courses (price_minor, id) WHERE status = 'published';
CREATE INDEX ix_courses_rating ON courses ((COALESCE(rating_avg, 0)), id) WHERE status = 'published';

CREATE TABLE lessons (
    id         uuid PRIMARY KEY,
    course_id  uuid NOT NULL REFERENCES courses (id) ON DELETE CASCADE,
    position   integer NOT NULL,
    title      text NOT NULL,
    body       text NOT NULL,
    duration_s integer NOT NULL,
    -- Checked at the commit, so that lessons can swap places.
    CONSTRAINT uq_lessons_course_id_position UNIQUE (course_id, position) DEFERRABLE INITIALLY DEFERRED
);

-- What a list shows of a course. PostgreSQL puts the view into the query that uses it, so the
-- indexes above still work.
CREATE VIEW course_cards AS
SELECT courses.id, courses.slug, courses.title, courses.summary, categories.slug AS category,
       courses.level, courses.price_minor, courses.currency, courses.rating_avg, courses.rating_count,
       users.display_name AS instructor_name,
       courses.status, courses.published_at, courses.sales, courses.category_id
FROM courses
JOIN categories ON categories.id = courses.category_id
JOIN users ON users.id = courses.instructor_id;
