-- One schema for each module, and a role that may use nothing else.
--
-- The tables move and keep their rows, indexes and triggers. Stage 1 may still run and looks for
-- the old names, so views take their place until 0020. PostgreSQL passes every read, write and
-- lock through such a simple view.

LOCK TABLE orders, payments, courses, enrolments, reviews, order_lines, cart_items, lessons, progress,
    users, refresh_tokens, rate_limit_hits, categories, provider_events IN ACCESS EXCLUSIVE MODE;

-- A module checks other modules' ids with a call or trusts an event. The database cannot do it
-- across schemas that may live in different databases one day.
ALTER TABLE courses DROP CONSTRAINT courses_instructor_id_fkey;
ALTER TABLE cart_items DROP CONSTRAINT cart_items_user_id_fkey, DROP CONSTRAINT cart_items_course_id_fkey;
ALTER TABLE orders DROP CONSTRAINT orders_user_id_fkey;
ALTER TABLE order_lines DROP CONSTRAINT order_lines_course_id_fkey;
ALTER TABLE payments DROP CONSTRAINT payments_order_id_fkey;
ALTER TABLE enrolments DROP CONSTRAINT enrolments_user_id_fkey, DROP CONSTRAINT enrolments_course_id_fkey,
    DROP CONSTRAINT enrolments_order_id_fkey;
ALTER TABLE progress DROP CONSTRAINT progress_user_id_fkey, DROP CONSTRAINT progress_lesson_id_fkey;
ALTER TABLE reviews DROP CONSTRAINT reviews_user_id_fkey, DROP CONSTRAINT reviews_course_id_fkey;
DROP INDEX ix_progress_lesson_id; -- only that foreign key used it

CREATE SCHEMA identity;
ALTER TABLE users SET SCHEMA identity;
ALTER TABLE refresh_tokens SET SCHEMA identity;
ALTER TABLE rate_limit_hits SET SCHEMA identity;

CREATE SCHEMA catalog;
ALTER TABLE categories SET SCHEMA catalog;
ALTER TABLE courses SET SCHEMA catalog;
ALTER TABLE lessons SET SCHEMA catalog;

CREATE SCHEMA ordering;
ALTER TABLE cart_items SET SCHEMA ordering;
ALTER TABLE orders SET SCHEMA ordering;
ALTER TABLE order_lines SET SCHEMA ordering;

CREATE SCHEMA payments;
ALTER TABLE payments SET SCHEMA payments;
ALTER TABLE provider_events SET SCHEMA payments;

CREATE SCHEMA learning;
ALTER TABLE enrolments SET SCHEMA learning;
ALTER TABLE progress SET SCHEMA learning;
ALTER TABLE reviews SET SCHEMA learning;

CREATE SCHEMA recommendations;

-- What a list shows of a course, without a look at the users. The view of stage 1 stays as it is.
CREATE VIEW catalog.course_cards AS
SELECT courses.id, courses.slug, courses.title, courses.summary, categories.slug AS category,
       courses.level, courses.price_minor, courses.currency, courses.rating_avg, courses.rating_count,
       courses.instructor_name, courses.status, courses.published_at, courses.category_id
FROM catalog.courses
JOIN catalog.categories ON categories.id = courses.category_id;

CREATE VIEW public.users AS SELECT * FROM identity.users;
CREATE VIEW public.refresh_tokens AS SELECT * FROM identity.refresh_tokens;
CREATE VIEW public.rate_limit_hits AS SELECT * FROM identity.rate_limit_hits;
CREATE VIEW public.categories AS SELECT * FROM catalog.categories;
CREATE VIEW public.courses AS SELECT * FROM catalog.courses;
CREATE VIEW public.lessons AS SELECT * FROM catalog.lessons;
CREATE VIEW public.cart_items AS SELECT * FROM ordering.cart_items;
CREATE VIEW public.orders AS SELECT * FROM ordering.orders;
CREATE VIEW public.order_lines AS SELECT * FROM ordering.order_lines;
CREATE VIEW public.payments AS SELECT * FROM payments.payments;
CREATE VIEW public.provider_events AS SELECT * FROM payments.provider_events;
CREATE VIEW public.enrolments AS SELECT * FROM learning.enrolments;
CREATE VIEW public.progress AS SELECT * FROM learning.progress;
CREATE VIEW public.reviews AS SELECT * FROM learning.reviews;

-- Nobody can log in with these roles. The application connects with its own user and takes the
-- role of a module for each connection. Roles belong to the whole server, so another database may
-- have made them already.
DO $$
DECLARE
    module text;
    role_name text;
BEGIN
    FOREACH module IN ARRAY ARRAY['identity', 'catalog', 'ordering', 'payments', 'learning', 'recommendations'] LOOP
        role_name := 'market_' || module;
        BEGIN
            EXECUTE format('CREATE ROLE %I NOLOGIN', role_name);
        EXCEPTION WHEN duplicate_object OR unique_violation THEN
            NULL;
        END;
        IF NOT pg_has_role(current_user, role_name, 'SET') THEN
            EXECUTE format('GRANT %I TO CURRENT_USER', role_name);
        END IF;
        EXECUTE format('GRANT USAGE ON SCHEMA %I TO %I', module, role_name);
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', module, role_name);
        -- For the tables of later migrations.
        EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %I',
            module, role_name);
    END LOOP;
END $$;
