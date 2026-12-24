-- Stage 2 begins. A module may not read the tables of another one, so it keeps a copy of what it
-- needs. These columns are new and empty, and the next file fills them.
--
-- Stage 1 may still run. It does not know the copies, so triggers write them in its place. A
-- module of stage 2 works under a role of its own (SET ROLE), so current_user differs from
-- session_user, and the triggers leave it alone. 0020 removes them.

LOCK TABLE orders, payments, courses, enrolments, reviews IN ACCESS EXCLUSIVE MODE;

ALTER TABLE orders
    ADD COLUMN payment_id uuid, -- the latest attempt to pay
    ADD COLUMN payment_status text,
    ADD COLUMN payment_failure_code text;
ALTER TABLE courses ADD COLUMN instructor_name text;
ALTER TABLE enrolments ADD COLUMN payment_id uuid; -- what paid for it, so that its refund ends it
ALTER TABLE reviews ADD COLUMN author_name text;
CREATE INDEX ix_enrolments_payment_id ON enrolments (payment_id);

CREATE FUNCTION stage1_order_payment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public.orders
    SET payment_id = NEW.id, payment_status = NEW.status, payment_failure_code = NEW.failure_code
    WHERE id = NEW.order_id AND (payment_id IS NULL OR payment_id <= NEW.id);
    RETURN NULL;
END $$;
CREATE TRIGGER stage1_order_payment AFTER INSERT OR UPDATE OF status ON payments
    FOR EACH ROW WHEN (current_user = session_user) EXECUTE FUNCTION stage1_order_payment();

CREATE FUNCTION stage1_instructor_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.instructor_name := (SELECT display_name FROM public.users WHERE id = NEW.instructor_id);
    RETURN NEW;
END $$;
CREATE TRIGGER stage1_instructor_name BEFORE INSERT ON courses
    FOR EACH ROW WHEN (NEW.instructor_name IS NULL) EXECUTE FUNCTION stage1_instructor_name();

CREATE FUNCTION stage1_author_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.author_name := (SELECT display_name FROM public.users WHERE id = NEW.user_id);
    RETURN NEW;
END $$;
CREATE TRIGGER stage1_author_name BEFORE INSERT ON reviews
    FOR EACH ROW WHEN (NEW.author_name IS NULL) EXECUTE FUNCTION stage1_author_name();

CREATE FUNCTION stage1_enrolment_payment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.payment_id := (SELECT id FROM public.payments WHERE order_id = NEW.order_id AND status = 'captured');
    RETURN NEW;
END $$;
CREATE TRIGGER stage1_enrolment_payment BEFORE INSERT OR UPDATE OF order_id ON enrolments
    FOR EACH ROW WHEN (current_user = session_user) EXECUTE FUNCTION stage1_enrolment_payment();
