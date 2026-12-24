-- Payments can move into a service with a database of its own. Both databases then have the tables,
-- and exactly one of them may write. This row says which one, and the trigger holds everybody to
-- it: every process and every version, also one that has not heard of the move.
--
--   here    this database is the one
--   moving  nobody writes, the rows are on their way
--   away    the other database is the one

CREATE TABLE payments.ownership (
    only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    state    text NOT NULL CHECK (state IN ('here', 'moving', 'away'))
);
INSERT INTO payments.ownership (state) VALUES ('here');
REVOKE INSERT, UPDATE, DELETE ON payments.ownership FROM market_payments; -- only a cut-over changes it

CREATE FUNCTION payments.refuse_when_moved() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF current_setting('market.moves_payments', true) = 'yes' THEN
        RETURN NULL; -- the cut-over itself copies the rows
    END IF;
    -- A change of the state takes this lock alone. So it waits for the transactions that write now,
    -- and those that come later wait for it and then see the new state.
    PERFORM pg_advisory_xact_lock_shared(7201225);
    IF NOT EXISTS (SELECT FROM payments.ownership WHERE state = 'here') THEN
        RAISE EXCEPTION 'payments does not write here' USING ERRCODE = 'MK001';
    END IF;
    RETURN NULL;
END $$;

CREATE TRIGGER refuse_when_moved BEFORE INSERT OR UPDATE OR DELETE ON payments.payments
    FOR EACH STATEMENT EXECUTE FUNCTION payments.refuse_when_moved();
CREATE TRIGGER refuse_when_moved BEFORE INSERT OR UPDATE OR DELETE ON payments.provider_events
    FOR EACH STATEMENT EXECUTE FUNCTION payments.refuse_when_moved();
CREATE TRIGGER refuse_when_moved BEFORE INSERT OR UPDATE OR DELETE ON payments.outbox
    FOR EACH STATEMENT EXECUTE FUNCTION payments.refuse_when_moved();
CREATE TRIGGER refuse_when_moved BEFORE INSERT OR UPDATE OR DELETE ON payments.inbox
    FOR EACH STATEMENT EXECUTE FUNCTION payments.refuse_when_moved();
