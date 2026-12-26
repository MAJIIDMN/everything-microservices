#!/bin/sh
# Puts a backup of the payments database back into a running stage 3:
#   scripts/restore-payments.sh payments.dump
# The core knows which payments came after the backup, and the provider knows what became of them.
# It works for a backup from the time when payments worked in its service, so after the cut-over.
# Payments forgets the refunds that were asked for since then, so they are asked for again.
set -eu
backup=$1
test -s "$backup"
dc="docker compose --file $(dirname "$0")/../deploy/compose.stage3.yaml"
known=$(mktemp)
asked=$(mktemp)
trap 'rm -f "$known" "$asked"; $dc start payments' EXIT # also when the backup is no good

# Everything happens in a second database first. The old one goes when nothing can fail any more.
$dc stop payments
$dc exec -T payments-db psql -U payments -d postgres -qv ON_ERROR_STOP=1 \
	-c 'DROP DATABASE IF EXISTS restored' -c 'CREATE DATABASE restored'
$dc exec -T payments-db pg_restore -U payments -d restored --exit-on-error <"$backup"

# First the events and then the orders, so that no event is taken for done whose refund is not known.
$dc exec -T core-db psql -U market -qv ON_ERROR_STOP=1 -c "COPY (
	SELECT id FROM ordering.outbox WHERE type = 'RefundRequested' AND published_at IS NOT NULL) TO STDOUT" >"$asked"
$dc exec -T core-db psql -U market -qv ON_ERROR_STOP=1 -c "COPY (
	SELECT payment_id, id, total_minor, currency, payment_started_at,
		payment_status = 'captured' AND status IN ('refund_pending', 'cancelled')
	FROM ordering.orders WHERE payment_id IS NOT NULL) TO STDOUT" >"$known"
{
	echo 'BEGIN;
		CREATE TEMPORARY TABLE known (id uuid, order_id uuid, amount bigint, currency text, started timestamptz, refund boolean);
		COPY known FROM STDIN;'
	cat "$known"
	printf '%s\n' '\.' "
		-- As if the answer of the provider was lost: payments asks for it.
		INSERT INTO payments.payments (id, order_id, amount_minor, currency, status, next_check_at, created_at, updated_at)
		SELECT id, order_id, amount, currency, 'processing', now(), started, now() FROM known ON CONFLICT (id) DO NOTHING;
		UPDATE payments.payments SET refund_requested_at = now(), next_check_at = now() FROM known
		WHERE known.id = payments.id AND refund AND payments.status <> 'refunded' AND refund_requested_at IS NULL;
		CREATE TEMPORARY TABLE asked (id uuid);
		COPY asked FROM STDIN;"
	cat "$asked"
	printf '%s\n' '\.' "
		INSERT INTO payments.inbox (event_id, processed_at) SELECT id, now() FROM asked ON CONFLICT DO NOTHING;
		-- The provider may have paid back some that the backup calls captured.
		UPDATE payments.payments SET next_check_at = now() WHERE status = 'captured' AND refund_requested_at IS NULL;
		COMMIT;
		-- A backup holds no statistics, and without them PostgreSQL may read whole tables for each query.
		ANALYZE;"
} | $dc exec -T payments-db psql -U payments -d restored -qv ON_ERROR_STOP=1

$dc exec -T payments-db psql -U payments -d postgres -qv ON_ERROR_STOP=1 \
	-c 'DROP DATABASE payments WITH (FORCE)' -c 'ALTER DATABASE restored RENAME TO payments'
