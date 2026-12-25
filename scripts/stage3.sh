#!/usr/bin/env bash
# Runs a command against a fresh stage 3, and removes it afterwards with its data. Payments and
# recommendations start in the core. Needs Docker and `make web`. BASE_URL and PROVIDER_URL tell the command where it is, and
# `docker compose` finds it without more arguments.
set -euo pipefail
cd "$(dirname "$0")/.."

export STAGE3_PREBUILT=${STAGE3_PREBUILT:-} # not empty: the images are here already, see `make images`
work=$(mktemp -d)
cp -r deploy/traefik/routes "$work/routes"
rm -f "$work"/routes/{cores,payments,recommendations}.yaml # of a stage that somebody else runs
chmod -R a+rX "$work"
scripts/stage3-env.sh >"$work/env"

export COMPOSE_FILE=$PWD/deploy/compose.stage3.yaml COMPOSE_ENV_FILES=$work/env
if [ -n "${OBSERVE:-}" ]; then COMPOSE_FILE+=:$PWD/deploy/compose.observe.yaml; fi # traces and metrics
export JAEGER_PORT=${JAEGER_PORT:-18088} PROMETHEUS_PORT=${PROMETHEUS_PORT:-18089}
# Set these four to run two of them side by side.
export STAGE3_NAME=${STAGE3_NAME:-everything-ms-test} STAGE3_SUBNET=${STAGE3_SUBNET:-10.231.19}
export STAGE3_PORT=${STAGE3_PORT:-18082} STAGE3_PROVIDER_PORT=${STAGE3_PROVIDER_PORT:-18083}
export STAGE3_ROUTES=$work/routes STAGE3_USER=$(id -u):$(id -g)
# Some journeys wait for these times, and every test registers its own users.
export TIME_TO_PAY=30s CHECK_PAYMENTS_AFTER=10s REGISTRATIONS_PER_ADDRESS=100000
export BASE_URL=http://127.0.0.1:$STAGE3_PORT PROVIDER_URL=http://127.0.0.1:$STAGE3_PROVIDER_PORT

stop() {
  status=$?
  trap - EXIT
  if [ $status -ne 0 ]; then docker compose logs --no-color core cores payments recommendations fakepay gateway 2>&1 | grep -v '"level":"INFO"' | tail -n 200 >&2 || true; fi
  docker compose down --volumes --timeout 25 2>/dev/null
  rm -r "$work"
  exit $status
}
trap stop EXIT

if [ -z "$STAGE3_PREBUILT" ]; then docker compose build --quiet; fi
docker compose up --detach --wait --quiet-pull 2>"$work/up.log" || { cat "$work/up.log" >&2; exit 1; }
curl --silent --show-error --fail --output /dev/null "$BASE_URL/readyz"
"$@"
