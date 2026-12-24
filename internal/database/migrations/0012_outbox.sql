-- The way of an event: written into the outbox of its module together with the change that it
-- tells, sent by the relay, and noted in the inbox of each listener together with its reaction.
--
-- shortcut: nobody deletes sent events or old notes. Delete those of last month once the tables
-- get large.

CREATE TABLE catalog.outbox (
    id              uuid PRIMARY KEY, -- of the event
    type            text NOT NULL,
    payload         jsonb NOT NULL, -- the whole event, see contracts/events/
    occurred_at     timestamptz NOT NULL,
    published_at    timestamptz, -- all listeners have it
    attempts        integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL -- also the end of the time that a relay has reserved
);
CREATE INDEX ix_outbox_waiting ON catalog.outbox (next_attempt_at) WHERE published_at IS NULL;

CREATE TABLE ordering.outbox (LIKE catalog.outbox INCLUDING ALL);
CREATE TABLE payments.outbox (LIKE catalog.outbox INCLUDING ALL);
CREATE TABLE learning.outbox (LIKE catalog.outbox INCLUDING ALL);

CREATE TABLE catalog.inbox (
    event_id     uuid PRIMARY KEY,
    processed_at timestamptz NOT NULL
);
CREATE TABLE ordering.inbox (LIKE catalog.inbox INCLUDING ALL);
CREATE TABLE payments.inbox (LIKE catalog.inbox INCLUDING ALL);
CREATE TABLE learning.inbox (LIKE catalog.inbox INCLUDING ALL);
CREATE TABLE recommendations.inbox (LIKE catalog.inbox INCLUDING ALL);
