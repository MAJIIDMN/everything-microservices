-- Carts and orders.

CREATE TABLE cart_items (
    user_id   uuid NOT NULL REFERENCES users (id),
    course_id uuid NOT NULL REFERENCES courses (id),
    added_at  timestamptz NOT NULL,
    PRIMARY KEY (user_id, course_id)
);

CREATE TABLE orders (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users (id),
    status          text NOT NULL,
    total_minor     bigint NOT NULL,
    currency        text NOT NULL,
    idempotency_key uuid NOT NULL,
    request_hash    bytea NOT NULL,
    created_at      timestamptz NOT NULL,
    expires_at      timestamptz NOT NULL,
    completed_at    timestamptz,
    refund_reason   text,
    CONSTRAINT uq_orders_user_id_idempotency_key UNIQUE (user_id, idempotency_key),
    CONSTRAINT ck_orders_status CHECK (status IN (
        'pending_payment', 'paid', 'completed', 'cancelled', 'refund_pending', 'refunded')),
    CONSTRAINT ck_orders_total CHECK (total_minor > 0)
);
CREATE INDEX ix_orders_user_id_id ON orders (user_id, id);
CREATE INDEX ix_orders_unpaid ON orders (expires_at) WHERE status = 'pending_payment';

-- Title and price are copies: an order does not change with the course.
CREATE TABLE order_lines (
    order_id    uuid NOT NULL REFERENCES orders (id),
    course_id   uuid NOT NULL REFERENCES courses (id),
    title       text NOT NULL,
    price_minor integer NOT NULL,
    PRIMARY KEY (order_id, course_id)
);
CREATE INDEX ix_order_lines_course_id_order_id ON order_lines (course_id, order_id);
