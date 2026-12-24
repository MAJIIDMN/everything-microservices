#!/usr/bin/env bash
# The journeys in Firefox and WebKit. Runs inside of stage3.sh. WebKit keeps no Secure cookie without
# HTTPS, not even on 127.0.0.1, so it gets a proxy with a certificate that is made here.
set -euo pipefail

port=18443
work=$(mktemp -d)
trap 'kill "${proxy:-}" 2>/dev/null || true; rm -r "$work"' EXIT
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj /CN=127.0.0.1 \
  -keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
node -e '
const [target, port, work] = process.argv.slice(1), { readFileSync } = require("node:fs"), http = require("node:http")
require("node:https").createServer({ key: readFileSync(work + "/key.pem"), cert: readFileSync(work + "/cert.pem") }, (from, to) => {
  const { method, url, headers } = from
  from.pipe(http.request(target + url, { method, headers }, (answer) => {
    to.writeHead(answer.statusCode, answer.headers)
    answer.pipe(to)
  }).on("error", () => to.destroy()))
}).listen(port, "127.0.0.1")' "$BASE_URL" "$port" "$work" &
proxy=$!

# axe needs a minute per screen in Firefox on a small machine. Hence the time limit.
status=0
pnpm --filter e2e exec playwright test --timeout=90000 --browser=firefox || status=1
BASE_URL=https://127.0.0.1:$port pnpm --filter e2e exec playwright test --timeout=90000 --browser=webkit || status=1
exit $status
