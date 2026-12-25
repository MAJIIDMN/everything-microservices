#!/usr/bin/env bash
# Prints the secrets of a new stage 3, for deploy/.env. The letter in front keeps the broker from
# reading a password as a number.
set -euo pipefail
secret() { echo "s$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"; }
MARKET_TOKEN_SECRET=$(secret)
export MARKET_TOKEN_SECRET
echo "MARKET_TOKEN_SECRET=$MARKET_TOKEN_SECRET"
echo "STAGE3_USER=$(id -u):$(id -g)" # who may write the routes of the gateway
market=(go run ./cmd/market)
if [ -n "${STAGE3_PREBUILT:-}" ]; then market=(docker run --rm --env MARKET_TOKEN_SECRET everything-ms-market); fi
echo "TOKEN_KEY=$(cd "$(dirname "$0")/.." && "${market[@]}" token-key)" # the public half
for name in WEBHOOK_SECRET PAYMENTS_SERVICE_SECRET \
  CORE_DB_PASSWORD PAYMENTS_DB_PASSWORD RECOMMENDATIONS_DB_PASSWORD \
  NATS_CORE_PASSWORD NATS_PAYMENTS_PASSWORD NATS_RECOMMENDATIONS_PASSWORD; do
  echo "$name=$(secret)"
done
