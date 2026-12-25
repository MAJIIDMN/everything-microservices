#!/usr/bin/env bash
# The end-to-end tests with both modules in both places: a purchase while the core does everything, and
# all journeys after payments and recommendations moved. Runs inside of stage3.sh.
set -euo pipefail

# Counts all lines. grep -q would end early, and the pipe would then look like a failure.
requests() { docker compose logs --no-log-prefix "$1" | grep -c "$2" || true; }
webhooks() { requests payments 'POST /v1/payments/webhook'; }

pnpm --filter e2e test -g 'J[123] '
if [ "$(webhooks)" != 0 ]; then echo "the service got webhooks before it was its turn" >&2; exit 1; fi

docker compose run --rm operator cutover payments
docker compose run --rm operator cutover recommendations 100

pnpm --filter e2e test
if [ "$(webhooks)" = 0 ]; then echo "the gateway sent no webhook to the service" >&2; exit 1; fi

if [ "$(requests recommendations 'GET /v1/recommendations')" = 0 ]; then
  echo "the gateway sent nothing to the recommendations service" >&2; exit 1
fi

docker compose run --rm operator audit
docker compose run --rm operator cutover payments rollback
docker compose run --rm operator cutover recommendations 0
docker compose run --rm operator audit

# The last step has no way back, so it comes last: the core gives its old tables up, and the shop goes on.
docker compose run --rm operator cutover payments
docker compose run --rm operator cutover recommendations 100
docker compose run --rm operator retire payments # only looks
docker compose run --rm operator retire payments for good
docker compose run --rm operator retire recommendations for good
if docker compose run --rm operator cutover payments rollback; then echo "payments went back to tables that are gone" >&2; exit 1; fi
pnpm --filter e2e test -g 'J[126] '
docker compose run --rm operator audit
