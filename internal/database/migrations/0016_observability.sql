-- What an operator wants to see of a purchase that is on its way.

-- The trace in which a payment started. The report of the provider arrives in a request of its own
-- and goes on with this one. NULL when nobody records traces.
ALTER TABLE payments.payments ADD COLUMN traceparent text;

-- Since when an order waits for something: a payment, a course or a refund. It counts only while the
-- order moves. Orders from before have no value, and created_at takes its place.
ALTER TABLE ordering.orders ADD COLUMN moving_since timestamptz;
CREATE INDEX ix_orders_moving ON ordering.orders (moving_since)
    WHERE status IN ('paid', 'refund_pending') OR payment_status = 'processing';
