-- What the checkout needs once its events can overtake each other.

-- The refund of a payment can arrive before the order that it paid. Then the order must not be
-- delivered any more.
CREATE TABLE learning.refunded_payments (
    payment_id uuid PRIMARY KEY
);

-- Finds attempts that never reached payments, because the process died in between.
ALTER TABLE ordering.orders ADD COLUMN payment_started_at timestamptz;
CREATE INDEX ix_orders_processing ON ordering.orders (payment_started_at) WHERE payment_status = 'processing';
