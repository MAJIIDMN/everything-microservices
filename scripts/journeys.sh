#!/usr/bin/env bash
# The end-to-end tests with payments in both places: a purchase while the core does the payments, and
# all journeys after they moved. Runs inside of stage3.sh.
set -euo pipefail

webhooks() { docker compose logs --no-log-prefix payments | grep -c 'POST /v1/payments/webhook' || true; }

pnpm --filter e2e test -g 'J[123] '
if [ "$(webhooks)" != 0 ]; then echo "the service got webhooks before it was its turn" >&2; exit 1; fi

docker compose exec -T core-db psql -qU market -c "UPDATE payments.ownership SET state = 'away'"
docker compose exec -T payments-db psql -qU payments -c "UPDATE payments.ownership SET state = 'here'"
cp deploy/traefik/payments-to-service.yaml "$STAGE3_ROUTES/payments.yaml"

pnpm --filter e2e test
if [ "$(webhooks)" = 0 ]; then echo "the gateway sent no webhook to the service" >&2; exit 1; fi
