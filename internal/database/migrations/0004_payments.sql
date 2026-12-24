-- Payments, the reports of the provider, and who owns which course.

CREATE TABLE payments (
    id                  uuid PRIMARY KEY, -- the provider knows a charge by this id
    order_id            uuid NOT NULL REFERENCES orders (id),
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
CREATE INDEX ix_payments_order_id ON payments (order_id, id);
-- An order cannot be paid twice, whatever the code does.
CREATE UNIQUE INDEX uq_payments_active ON payments (order_id) WHERE status IN ('processing', 'captured');
CREATE INDEX ix_payments_unsettled ON payments (next_check_at)
    WHERE status = 'processing' OR (refund_requested_at IS NOT NULL AND status <> 'refunded');

CREATE TABLE provider_events (
    provider_event_id text PRIMARY KEY,
    type              text NOT NULL,
    charge_id         text NOT NULL,
    payload           jsonb NOT NULL,
    received_at       timestamptz NOT NULL
);
CREATE INDEX ix_provider_events_charge_id ON provider_events (charge_id);

CREATE TABLE enrolments (
    user_id    uuid NOT NULL REFERENCES users (id),
    course_id  uuid NOT NULL REFERENCES courses (id),
    order_id   uuid NOT NULL REFERENCES orders (id),
    status     text NOT NULL,
    granted_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, course_id),
    CONSTRAINT ck_enrolments_status CHECK (status IN ('active', 'revoked'))
);
CREATE INDEX ix_enrolments_order_id ON enrolments (order_id);
CREATE INDEX ix_enrolments_library ON enrolments (user_id, status, granted_at, course_id);
