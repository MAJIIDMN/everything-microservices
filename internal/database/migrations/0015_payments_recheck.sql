-- Payments that have ended are asked about again, at growing intervals, because the reports of the
-- provider can get lost, see docs/adr/0022-rechecks.md. next_check_at is NULL after the last time.
--
-- The rows that exist already keep their next_check_at, which is over. So each of them is asked
-- about at least once.
ALTER TABLE payments.payments ALTER COLUMN next_check_at DROP NOT NULL;
CREATE INDEX ix_payments_recheck ON payments.payments (next_check_at)
    WHERE status IN ('captured', 'failed') AND refund_requested_at IS NULL AND next_check_at IS NOT NULL;
