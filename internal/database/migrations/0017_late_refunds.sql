-- Money that arrived after its order was cancelled has to go back. Until then the order counts as one
-- that waits, so the index of StuckOrders has to hold it.

DROP INDEX ordering.ix_orders_moving;
CREATE INDEX ix_orders_moving ON ordering.orders (moving_since)
    WHERE status IN ('paid', 'refund_pending') OR payment_status = 'processing' OR status = 'cancelled' AND payment_status = 'captured';
