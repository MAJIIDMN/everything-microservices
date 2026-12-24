-- Runs when no process of stage 1 is left. `market migrate expand` stops before this file.

DROP FUNCTION stage1_order_payment, stage1_instructor_name, stage1_author_name, stage1_enrolment_payment CASCADE;
ALTER TABLE courses ALTER COLUMN instructor_name SET NOT NULL;
ALTER TABLE reviews ALTER COLUMN author_name SET NOT NULL;
