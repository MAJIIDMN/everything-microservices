-- Payments has left the core for good. `market retire payments` runs this file, and nothing else does.
-- Its rows are in the database of the service. Afterwards payments cannot come back.

DO $$
BEGIN
    -- A move takes the same lock before it changes the owner, see the trigger in 0014.
    PERFORM pg_advisory_xact_lock(7201225);
    IF NOT EXISTS (SELECT FROM payments.ownership WHERE state = 'away') THEN
        RAISE EXCEPTION 'payments has not left this database';
    END IF;
END $$;

-- payments.ownership stays. It tells the core to ask the service.
DROP TABLE payments.payments, payments.provider_events, payments.outbox, payments.inbox;
DROP FUNCTION payments.refuse_when_moved();
