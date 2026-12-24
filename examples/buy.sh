#!/usr/bin/env bash
# One purchase over HTTP: write a course, buy it, get the money back. Needs curl, jq, uuidgen, a running
# application and a running fake provider.
set -euo pipefail
api=${1:-http://127.0.0.1:18080}/v1
run=$RANDOM$RANDOM

# call TOKEN METHOD PATH [curl arguments]
call() {
  curl --silent --show-error --fail-with-body --request "$2" "$api$3" \
    --header "Authorization: Bearer $1" --header 'Content-Type: application/json' "${@:4}"
}
sign_up() { # NAME ROLE
  call none POST /auth/register --data "{\"email\": \"$1.$run@example.com\", \"display_name\": \"$1\",
    \"password\": \"correct horse battery\", \"role\": \"$2\"}" | jq -r .access_token
}
show_order() { call "$learner" GET "/orders/$order" | jq -c '{order: .status, payment: .payment.status}'; }

instructor=$(sign_up grace instructor)
learner=$(sign_up ada learner)

course=$(call "$instructor" POST /instructor/courses --data '{
  "title": "Go for shops", "summary": "Sell things", "description": "All about carts",
  "category": "programming", "level": "beginner", "price_minor": 4900,
  "lessons": [{"title": "One", "body": "Hello", "duration_s": 60}]}' | jq -r .id)
call "$instructor" POST "/instructor/courses/$course/publish" >/dev/null

call "$learner" PUT "/cart/items/$course" >/dev/null
order=$(call "$learner" POST /orders --header "Idempotency-Key: $(uuidgen)" \
  --data '{"expected_total": {"amount_minor": 4900, "currency": "USD"}}' | jq -r .id)

echo "The card is declined"
call "$learner" POST "/orders/$order/payment" --data '{"payment_token": "tok_declined"}' >/dev/null
sleep 1 && show_order

echo "Another card works"
call "$learner" POST "/orders/$order/payment" --data '{"payment_token": "tok_ok"}' >/dev/null
sleep 1 && show_order

echo "The learner wants the money back"
call "$learner" POST "/orders/$order/refund" --data '{"reason": "Not for me"}' >/dev/null
sleep 3 && show_order
