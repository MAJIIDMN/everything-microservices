-- The database of the payments service. Its tables are those of the module in the core, so the same
-- queries work in both places and rows can move in both directions. A test compares the two.

CREATE SCHEMA payments;

CREATE TABLE payments.payments (
    id                  uuid PRIMARY KEY, -- the provider knows a charge by this id
    order_id            uuid NOT NULL,
    amount_minor        bigint NOT NULL,
    currency            text NOT NULL,
    status              text NOT NULL,
    provider_ref        text CONSTRAINT uq_payments_provider_ref UNIQUE,
    failure_code        text,
    refund_requested_at timestamptz,
    next_check_at       timestamptz NOT NULL,
    created_at          timestamptz NOT NULL,
    updated_at          timestamptz NOT NULL,
    CONSTRAINT ck_payments_status CHECK (status IN ('processing', 'captured', 'failed', 'refunded')),
    CONSTRAINT ck_payments_amount CHECK (amount_minor > 0)
);
CREATE INDEX ix_payments_order_id ON payments.payments (order_id, id);
-- An order cannot be paid twice, whatever the code does.
CREATE UNIQUE INDEX uq_payments_active ON payments.payments (order_id) WHERE status IN ('processing', 'captured');
CREATE INDEX ix_payments_unsettled ON payments.payments (next_check_at)
    WHERE status = 'processing' OR (refund_requested_at IS NOT NULL AND status <> 'refunded');

CREATE TABLE payments.provider_events (
    provider_event_id text PRIMARY KEY,
    type              text NOT NULL,
    charge_id         text NOT NULL,
    payload           jsonb NOT NULL,
    received_at       timestamptz NOT NULL
);
CREATE INDEX ix_provider_events_charge_id ON payments.provider_events (charge_id);

-- For the ways of an event see docs/adr/0006-outbox-and-inbox.md.
CREATE TABLE payments.outbox (
    id              uuid PRIMARY KEY, -- of the event
    type            text NOT NULL,
    payload         jsonb NOT NULL, -- the whole event, see contracts/events/
    occurred_at     timestamptz NOT NULL,
    published_at    timestamptz, -- the broker has it
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL -- also the end of the time that a relay has reserved
);
CREATE INDEX outbox_next_attempt_at_idx ON payments.outbox (next_attempt_at) WHERE published_at IS NULL;

CREATE TABLE payments.inbox (
    event_id     uuid PRIMARY KEY,
    processed_at timestamptz NOT NULL
);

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
INSERT INTO payments.ownership (state) VALUES ('away'); -- until a cut-over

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

-- The role of the module, as in the core. Roles belong to the whole server, so it may exist.
DO $$
BEGIN
    BEGIN
        CREATE ROLE market_payments NOLOGIN;
    EXCEPTION WHEN duplicate_object OR unique_violation THEN
        NULL;
    END;
    IF NOT pg_has_role(current_user, 'market_payments', 'SET') THEN
        EXECUTE 'GRANT market_payments TO CURRENT_USER';
    END IF;
END $$;
GRANT USAGE ON SCHEMA payments TO market_payments;
GRANT SELECT, INSERT, UPDATE, DELETE ON payments.payments, payments.provider_events, payments.outbox, payments.inbox TO market_payments;
GRANT SELECT ON payments.ownership TO market_payments;
