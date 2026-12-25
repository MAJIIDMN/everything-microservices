# Backend-frontend contract: course marketplace

[openapi.yaml](openapi.yaml) is the source of truth. This file holds the rules a schema cannot express. The frontend generates its types from the YAML and never writes them by hand.

## Rules

| Topic | Rule |
|---|---|
| Base path | `/v1`, same origin as the frontend |
| Format | JSON, `snake_case`, UTC times in RFC 3339 |
| Money | `{ "amount_minor": 4900, "currency": "USD" }`. Never a float |
| Unknown fields | The frontend ignores them. The backend rejects them in requests with 422, except inside a `Money` and in provider events |
| Unknown enum values | The frontend shows a neutral label and does not crash |
| Lists | Cursor pagination: `limit` (1 to 50, default 20), `next_cursor` or `null`. No total count. A page can hold fewer items than `limit`: own courses stop at 8 MiB of lesson text. Only `next_cursor: null` is the end |
| Integers | Written without a fraction. `1.0` answers 422 |
| Text | A NUL character answers 422, PostgreSQL cannot store it |
| Size | A request body has up to 64 KiB, a course up to 8 MiB. A larger one answers 422 with the code `too_large` |
| Ids | The usual form of a UUID, 36 characters |
| Emails | ASCII letters, and a domain with a dot. The answer shows them in lower case |
| `duration_s` | Up to 2147483647. A higher value answers 422 |
| Tracing | The backend returns `X-Request-Id`. The frontend shows it on error screens |

## Authentication

1. `POST /v1/auth/login` returns `access_token` (15 minutes) and sets the `refresh_token` cookie (30 days, path `/v1/auth`).
2. The frontend keeps the access token in memory only and sends `Authorization: Bearer <token>`.
3. On a 401 it calls `POST /v1/auth/refresh` once, then repeats the request. Parallel 401s share one refresh.
4. If the refresh fails, it clears its cache and opens the login page with a return path.
5. The page calls refresh on load to restore a session.
6. A refresh token works once. A second use ends the session on that device, so two tabs must not refresh at the same time.
7. `logout` answers 204 also without a cookie. An access token that was handed out stays valid until it expires.
8. Login allows 5 wrong passwords per account and address in 15 minutes and 100 wrong passwords per address, registration 20 accounts per address. An IPv6 address counts with its whole /64 network.

## Errors

Every error is `application/problem+json`:

```json
{
  "type": "about:blank",
  "title": "Order already paid",
  "status": 409,
  "code": "order_already_paid",
  "detail": "This order was paid and cannot be paid again.",
  "request_id": "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11",
  "errors": []
}
```

The frontend decides on `code`, never on `title` or `detail`. For `validation_failed`, `errors` lists `{ "field": "email", "code": "invalid_format" }`. It names at most 500 mistakes, and it shortens long names of unknown fields.

| Status | `code` | Frontend reaction |
|---|---|---|
| 401 | `unauthenticated` | Refresh once, then log in |
| 401 | `invalid_credentials` | Message on the form |
| 403 | `forbidden` | "You have no access" page |
| 404 | `not_found` | Not-found page |
| 409 | `email_taken` | Message on the field |
| 409 | `already_enrolled` | Link to the course in the library |
| 409 | `course_unavailable` | Remove it from the cart and say so |
| 409 | `cart_empty` | Back to the cart |
| 409 | `cart_full` | A cart holds up to 100 courses |
| 409 | `price_changed` | Show the new total and ask again |
| 409 | `order_already_paid` | Reload the order |
| 409 | `payment_in_progress` | Keep polling |
| 409 | `order_not_payable` | Reload the order |
| 409 | `refund_not_allowed` | Show the reason |
| 409 | `already_reviewed` | Open the existing review |
| 409 | `course_not_publishable` | List what is missing from `errors` |
| 409 | `course_not_published` | Reload the course. A draft cannot be withdrawn |
| 409 | `version_conflict` | Reload the draft, keep the user's text |
| 422 | `validation_failed` | Messages on the fields |
| 422 | `idempotency_key_reused` | Bug. Report it, create a new key |
| 429 | `rate_limited` | Wait for `Retry-After` |
| 500 | `internal_error` | Error screen with the request id |
| 503 | `service_unavailable` | Error screen, try again after `Retry-After` |
| 503 | `payments_unavailable` | "Payment is not available right now. Your order is saved." |

## Courses

- A price of 0 in a draft means "no price yet". Such a course cannot be published.
- Publishing a published course or withdrawing a withdrawn one answers 200 and changes nothing.
- Withdrawing is final. Publishing again answers `course_not_publishable`.
- A published or withdrawn course must keep a price and at least one lesson.
- A withdrawn course answers 404 on its public page. Its owners keep it in their library.

## Checkout

1. `GET /v1/cart` shows current prices.
2. `POST /v1/orders` with a new UUID as `Idempotency-Key` and `expected_total`. A different total answers `price_changed`. The frontend keeps the key until it gets an answer, so a retry cannot create a second order. A learner's checkouts run one after the other. An error does not use up the key.
3. `POST /v1/orders/{id}/payment` answers 202. Payment is asynchronous in every stage, also in the monolith.
4. Poll `GET /v1/orders/{id}` after 0.5, 1, 2, 3, then every 5 seconds. Stop on `completed`, `cancelled`, `refunded`, or when `payment.status` is `failed`. After 60 seconds show "Still processing" with a link to the order.

More rules:

- `payment` on an order is the latest attempt. `expires_at` is set only while the order waits for a payment, `refundable_until` only while it is `completed`.
- Paying answers `course_unavailable` or `already_enrolled` when the order could not be delivered. An unknown token answers 422 on `payment_token`.
- When the provider cannot be reached, `payOrder` answers `payments_unavailable` and the attempt counts as failed. When it does not answer in time, `payOrder` answers 202 and the payment stays `processing` until the provider was asked.
- An order expires after 30 minutes, also while a payment is `processing`. A capture that comes later is refunded: the order stays `cancelled`, its payment becomes `refunded`.
- `cancelOrder` answers `payment_in_progress` while a payment is `processing`, and 200 for an order that is cancelled already.
- `refundOrder` covers the whole order, within 14 days after it was `completed`. The learner keeps the courses until the order is `refunded`. Asking again while it is `refund_pending` answers 202.

Test cards of the fake provider: `tok_ok`, `tok_declined`, `tok_slow` (captured after 8 seconds), `tok_lost_webhook` (captured, but the webhook never comes).

## Eventual consistency the frontend must accept

| After | This may lag | Frontend behaviour |
|---|---|---|
| Order `completed` | Recommendations | Nothing |
| Review posted | `rating` on the course page | Show the learner's own review at once |
| Course published | Search and recommendations | Link to the course page directly |

The limit is 5 seconds in normal operation. The e2e suite checks it.

## Who may call what

| Area | Guest | Learner | Instructor |
|---|---|---|---|
| Catalogue, recommendations | yes | yes | yes |
| Cart, orders, library, reviews | no | yes | yes |
| `/v1/instructor/*` | no | no | own courses only |

In the library, a course the learner does not own answers 404, not 403. Only `createReview` answers 403, because the course itself is public. A withdrawn course answers 404 for `listReviews`, but its owners can still review it. A review stays when its author gets a refund.

## Changing the contract

- Adding an optional response field or a new endpoint is allowed. Removing, renaming or tightening is not.
- A change edits `contracts/openapi.yaml` first, then the backend and the generated frontend types in the same commit.
- Each stage serves the file at `/openapi.yaml`. CI checks the answers of the code against it. A difference fails the build.
