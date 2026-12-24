-- Fills the new columns for the rows that were there before. The tables are in the order in which
-- stage 1 locks them, so neither waits for the other in a circle.
--
-- shortcut: each statement locks the rows it changes until the end. Work in batches when a table
-- has millions of rows.

UPDATE orders
SET payment_id = latest.id, payment_status = latest.status, payment_failure_code = latest.failure_code
FROM (SELECT DISTINCT ON (order_id) id, order_id, status, failure_code FROM payments ORDER BY order_id, id DESC) AS latest
WHERE latest.order_id = orders.id AND orders.payment_id IS NULL;

UPDATE courses SET instructor_name = users.display_name
FROM users WHERE users.id = courses.instructor_id AND courses.instructor_name IS NULL;

-- A refunded order has no captured payment any more, but the refunded one with the latest id.
UPDATE enrolments
SET payment_id = (
    SELECT payments.id FROM payments
    WHERE payments.order_id = enrolments.order_id AND payments.status IN ('captured', 'refunded')
    ORDER BY payments.status = 'captured' DESC, payments.id DESC LIMIT 1)
WHERE payment_id IS NULL;

UPDATE reviews SET author_name = users.display_name
FROM users WHERE users.id = reviews.user_id AND reviews.author_name IS NULL;
