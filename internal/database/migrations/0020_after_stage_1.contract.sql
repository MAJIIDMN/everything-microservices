-- Runs when no process of stage 1 is left. `market migrate expand` stops before this file.

DROP FUNCTION public.stage1_order_payment, public.stage1_instructor_name, public.stage1_author_name,
    public.stage1_enrolment_payment, public.stage1_course_copy, public.stage1_purchase_copy CASCADE;

DROP VIEW public.course_cards;
DROP VIEW public.users, public.refresh_tokens, public.rate_limit_hits, public.categories, public.courses, public.lessons,
    public.cart_items, public.orders, public.order_lines, public.payments, public.provider_events, public.enrolments,
    public.progress, public.reviews;

ALTER TABLE catalog.courses ALTER COLUMN instructor_name SET NOT NULL;
ALTER TABLE learning.reviews ALTER COLUMN author_name SET NOT NULL;
DROP INDEX catalog.ix_courses_popular; -- recommendations has its own
