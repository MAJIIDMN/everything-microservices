#!/usr/bin/env bash
# Runs a command against a fresh stage 2: the application on 127.0.0.1:18082 and the fake payment
# provider on 18083. Both stop with the command. Needs PostgreSQL, NATS and `make web`.
set -euo pipefail

work=$(mktemp -d)
pids=()
stop() {
  status=$?
  trap - EXIT
  kill "${pids[@]}" 2>/dev/null || true
  wait
  if [ $status -ne 0 ]; then grep -hv '"level":"INFO"' "$work"/*.log >&2 || true; fi
  rm -rf "$work"
  exit $status
}
trap stop EXIT

secret() { od -An -tx1 -N32 /dev/urandom | tr -d ' \n'; }
export BASE_URL=http://127.0.0.1:18082 PROVIDER_URL=http://127.0.0.1:18083
export MARKET_ADDRESS=${BASE_URL#http://} FAKEPAY_ADDRESS=${PROVIDER_URL#http://}
export MARKET_DATABASE_URL=${E2E_DATABASE_URL:-postgres://market:throwaway@127.0.0.1:18433/e2e}
export MARKET_BROKER_URL=${MARKET_TEST_NATS_URL:-nats://127.0.0.1:18422} MARKET_BROKER_STREAM=e2e-$$
export MARKET_TOKEN_SECRET MARKET_WEBHOOK_SECRET
MARKET_TOKEN_SECRET=$(secret)
MARKET_WEBHOOK_SECRET=$(secret)
export MARKET_PROVIDER_URL=$PROVIDER_URL MARKET_WEB_DIR=web/dist
export FAKEPAY_WEBHOOK_URL=$BASE_URL/v1/payments/webhook FAKEPAY_WEBHOOK_SECRET=$MARKET_WEBHOOK_SECRET
# Some journeys wait for these times, and every test registers its own users.
export MARKET_TIME_TO_PAY=30s MARKET_CHECK_PAYMENTS_AFTER=10s MARKET_REGISTRATIONS_PER_ADDRESS=100000

go build -o "$work/" ./cmd/market ./cmd/fakepay
"$work/market" migrate
"$work/fakepay" >"$work/fakepay.log" 2>&1 &
pids+=($!)
"$work/market" >"$work/market.log" 2>&1 &
pids+=($!)
for _ in $(seq 100); do
  kill -0 "${pids[@]}" # a process that could not start ends the script
  if curl --silent --fail --output /dev/null "$BASE_URL/readyz"; then break; fi
  sleep 0.1
done

"$@"
