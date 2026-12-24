#!/usr/bin/env bash
# Prints the secrets of a new stage 3, for deploy/.env. The letter in front keeps the broker from
# reading a password as a number.
set -euo pipefail
for name in MARKET_TOKEN_SECRET WEBHOOK_SECRET PAYMENTS_SERVICE_SECRET \
  CORE_DB_PASSWORD PAYMENTS_DB_PASSWORD NATS_CORE_PASSWORD NATS_PAYMENTS_PASSWORD; do
  echo "$name=s$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
done
