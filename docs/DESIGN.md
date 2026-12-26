# Design: everything-microservices

Status: stage 1 stays at the tag `stage-1-monolith` and stage 2 at `stage-2-modular`. Stage 3 is on `main`: events travel through a broker, and payments and recommendations can move into services of their own and back.
Decisions made while building are in [adr/](adr/). The HTTP rules are in
[API_CONTRACT.md](../contracts/API_CONTRACT.md).

## Problem and goals

Teams split a monolith into services and then find out what it costs. This project makes the same shop three times, behind one HTTP contract, so that the price of each step can be measured and read in the code.

Goals:

- Three working stages with the same contract, frontend and end-to-end tests.
- A checkout that never charges twice and never keeps money without delivering, in every stage.
- Measurements of latency, throughput and memory with the same load on each stage.
- Code that a reader can follow without knowing a framework.

Not goals: real payments, several currencies, free courses, video hosting, a Kubernetes setup, and a product for real customers.

## 1. Stack

| Part | Choice | Reason |
|---|---|---|
| Backend | Go, `net/http`, `pgx`, `sqlc`, SQL migrations | Small services that start fast, common in microservice jobs, and little hidden by a framework |
| Database | PostgreSQL only | Outbox polling needs `FOR UPDATE SKIP LOCKED`. A second dialect would test something we do not ship |
| Broker | NATS JetStream | One small binary, durable consumers, redelivery |
| Gateway | Traefik | File-based weighted routing is enough for the strangler cut-over |
| Boundaries | An import rule in the linter plus a database permission test | Imports and tables are both checked |
| Frontend | React, TypeScript, Vite, TanStack Query, `openapi-typescript` | Static build, types come from the contract |
| Tests | `go test` with the race detector, Schemathesis, Vitest, Playwright, k6 | |
| Traces and metrics | OpenTelemetry to Jaeger and Prometheus | Optional, and off by default |

Versions are pinned by the worker after checking the current releases.

## 2. Modules

| Module | Owns | Answers other modules | Publishes | Listens to |
|---|---|---|---|---|
| identity | users, refresh tokens, login attempts | | | |
| catalog | courses, lessons, categories, rating and sales of a course | `Courses(ids)`, `LessonIDs(courses)`, `Lessons(course)` | `CoursePublished`, `CourseUpdated` | `ReviewPosted`, `EnrolmentGranted`, `EnrolmentRevoked` |
| ordering | carts, orders, order lines | | `OrderPlaced`, `OrderPaid`, `OrderCancelled`, `RefundRequested` | `PaymentCaptured`, `PaymentFailed`, `PaymentRefunded`, `EnrolmentGranted`, `EnrolmentRejected`, `EnrolmentRevoked` |
| payments | payments, provider events | `Start(payment)`, `Known(payments)` | `PaymentCaptured`, `PaymentFailed`, `PaymentRefunded` | `RefundRequested` |
| learning | enrolments, progress, reviews | | `EnrolmentGranted`, `EnrolmentRejected`, `EnrolmentRevoked`, `ReviewPosted` | `OrderPaid`, `PaymentRefunded` |
| recommendations | a copy of the public courses, and who bought what | | | `CoursePublished`, `CourseUpdated`, `ReviewPosted`, `EnrolmentGranted`, `EnrolmentRevoked` |

Allowed synchronous dependencies: ordering → catalog, ordering → payments, learning → catalog. Everything else goes through events. Reviews live in learning because only enrolled learners may write one. That keeps catalog free of a cycle, see [ADR 0005](adr/0005-modules.md). [ADR 0008](adr/0008-calls-or-events.md) explains what is a call and what is an event. `make lint` checks the imports.

## 3. Stages

### Stage 1: monolith

```mermaid
flowchart LR
  B[Browser] --> A[Go app] --> D[(PostgreSQL, one schema)]
  F[Fake provider] -->|webhook| A
```

Layers (HTTP, rules, database), one schema, foreign keys across features, joins where they help, one transaction for "order paid and enrolment granted". A worker in the app expires unpaid orders and settles payments.

#### Stage 1 as built

This is the code at the tag `stage-1-monolith`.

| Package | Does |
|---|---|
| `cmd/market` | Starts the server and the worker, stops both in order |
| `internal/api` | HTTP: reads and checks requests, finds out who is calling, writes answers |
| `internal/service` | The rules. Each method is one use case and opens its own transactions |
| `internal/store` | Connection pool, migrations, SQL in `queries/`, and the Go code that `sqlc` makes from it |
| `internal/provider` | Client of the payment provider, and the check of its signature |
| `internal/worker` | Repeats the background jobs |
| `internal/auth` | Password hashes and tokens |
| `internal/web` | Serves the build of the frontend and its security headers, see [ADR 0015](adr/0015-serving-the-frontend.md) |
| `cmd/seed` | Fills a development shop through the API |
| `cmd/fakepay`, `internal/fakepay` | The payment provider for development and tests. It runs as its own process and knows the application only through HTTP |

`config`, `logging`, `problem` and `testdb` are small packages next to them.

The worker runs in each process and gives every job its own goroutine. Every second it expires orders, and it asks the provider about open payments, sends refunds, and asks again about some payments that have ended. Every 10 minutes it deletes old tokens and login attempts. On SIGTERM the process takes no new requests, finishes the open ones and the current round of each job, and stops after 20 seconds at the latest.

All tables live in one schema without the prefixes of section 5. These differ from section 5:

- `courses` also has `sales`, `updated_at` and a stored `search` vector. `sales` counts completed orders and makes the popular list cheap.
- `orders` also has `completed_at` and `refund_reason`.
- `payments` also has `refund_requested_at` and `next_check_at`, which is the queue of the worker, see [ADR 0013](adr/0013-provider-calls.md) and [ADR 0022](adr/0022-rechecks.md).
- `rate_limit_hits` counts login and registration attempts under a hash of the email and address.
- There are no `recommendations` tables. Pairs come from a join over the order lines of completed orders.
- Lists sort by the id where they can, because a UUIDv7 sorts by creation time.

A transaction that pays, delivers or refunds locks the order first and then its courses in the order of their ids. A new code path has to keep this order, or two transactions can wait for each other.

#### Frontend as built

`web/` is one React app for learners. Instructors use the API. It knows nothing about the stage behind it.

| Folder of `web/src` | Holds |
|---|---|
| `api/` | The typed client, the session of all tabs, queries, the polling of an order, the key of a checkout |
| `pages/` | One file per screen |
| `ui/` | Parts that several screens use |
| `test/` | A mocked API whose answers are checked against the types of the contract |

- TanStack Query holds all data of the server, under the operation id of the contract. The session is the only other shared state.
- The session follows [ADR 0016](adr/0016-one-session-for-all-tabs.md): one refresh for requests that fail together, and one for tabs that load together.
- An order is asked for again after 0.5, 1, 2, 3 and then every 5 seconds while it moves. After 60 seconds in one state the page says that it may be closed.
- The key of a checkout stays in `sessionStorage` until the order exists. A second try after a lost answer finds the first order.
- A change of the contract breaks the type check, and `make web` fails when a visit loads too much compressed JavaScript: more than 130 KB when it starts on the first page, 165 KB on the largest one, or 200 KB for all pages together.
- Yellow marks what the learner has done, and nothing else. A course is a strip of boxes, one per lesson, as wide as the lesson is long.

Known limits:

- An access token stays valid for up to 15 minutes after a logout.
- Behind a proxy all clients share one address, so the limits per address count all of them together. Stage 3 reads the address from its gateway.
- The worker settles one payment after the other. While the provider hangs, that is two or three per round.
- A page that is loaded again while its refresh is still running can sign the learner out.
- A course page knows the first 50 courses of a library. Later ones show "Add to cart", and the server refuses.

### Stage 2: modular monolith

```mermaid
flowchart LR
  B[Browser] --> A
  subgraph A[one process]
    ID[identity]
    CA[catalog]
    OR[ordering]
    PA[payments]
    LE[learning]
    RE[recommendations]
    BUS([in-process relay])
  end
  OR --> CA
  OR --> PA
  LE --> CA
  A --> D[(PostgreSQL, one schema per module)]
```

- One package per module: `api`, `public`, `domain`, `store`. Other modules may import `public` only.
- One PostgreSQL schema and role per module. No foreign keys across schemas.
- Events are written to the module's outbox in the same transaction. A relay in the process delivers them.
- Migration steps from stage 1: copy what other modules show, move the tables into schemas, drop cross-module foreign keys. Each step is one SQL file that can run while the app serves traffic, see [ADR 0018](adr/0018-schemas-and-migration.md).

#### Stage 2 as built

| Package | Does |
|---|---|
| `internal/modules/<name>` | One module: `api`, `domain`, `store`, and `public` where others may ask or listen |
| `internal/app` | Puts the modules together: connections, who may call whom, routes, background jobs |
| `internal/messaging` | Transactions of a module, the outbox, the inbox, and the relay between them |
| `internal/httpapi` | What all routes share: reading and checking requests, errors, who is calling |
| `internal/database` | Connection pools and all migrations |
| `internal/audit` | `market audit`: compares what the modules know about the same purchase |
| `internal/arch` | The import rule between the modules, as a test |
| `tests/upgrade` | Moves a shop from the real stage 1 to stage 2 under traffic |

`auth`, `config`, `logging`, `money`, `page`, `problem`, `worker`, `web` and `testdb` are small packages next to them. The payment provider's client moved to `modules/payments/provider`.

Each module that publishes has an `outbox`, and each that listens an `inbox`, see [ADR 0006](adr/0006-outbox-and-inbox.md). The relay runs in the application process and wakes up at each commit, see [ADR 0019](adr/0019-relay.md).

Known limits of stage 2, next to those of stage 1:

- When all six reports about a change get lost, the shop learns of it with the next recheck. A change more than 30 days after the end of a payment stays unknown then, and `market audit` does not see it either, see [ADR 0022](adr/0022-rechecks.md). The tags of stage 1 and stage 2 have no rechecks.
- Sent events and the notes in the inboxes are never deleted at the tag of stage 2. On `main` they go after three months.
- Both stages cannot serve at the same time. The switch needs a restart.
- After a crash, the events that were on their way wait for up to 30 seconds.

### Stage 3: microservices

```mermaid
flowchart LR
  B[Browser] --> G[Traefik]
  G --> C[core: identity, catalog, ordering, learning]
  G -->|/v1/payments, provider webhook| P[payments service]
  G -->|/v1/recommendations| R[recommendations service]
  C -->|start payment, HTTP| P
  C --> CD[(core db)]
  P --> PD[(payments db)]
  R --> RD[(recommendations db)]
  C <-->|events| N([NATS JetStream])
  P <-->|events| N
  R <-->|events| N
```

Payments goes first: it has the clearest boundary and the strictest failure rules. Recommendations goes second: it only reads events and may fail without hurting a sale.

#### Stage 3 as built

| Package | Does |
|---|---|
| `cmd/payments`, `internal/app/paymentsapp` | The payments service: the module `payments` with its own database, and no other module |
| `internal/modules/payments/client` | How the core calls it. Ordering sees the same interface as before |
| `internal/modules/payments/api/internal.go` | What the service answers the core, with the contract `contracts/payments-internal.yaml` |
| `internal/app/payments_place.go` | Picks the module or the service for each call, by the owner that the database names |
| `internal/database/payments`, `internal/database/recommendations` | The migrations of the services |
| `cmd/recommendations`, `internal/app/recommendationsapp` | The recommendations service. It only listens, and starts with a copy from the core, see [ADR 0023](adr/0023-recommendations-as-a-service.md) |
| `internal/serve` | Starts and stops a program. All programs share it |
| `internal/cutover` | Moves payments between two databases, copies recommendations, writes the routes of the gateway and the list of its cores, and removes the old tables |
| `internal/contracttest` | Compares answers with a contract, for the tests of both |
| `deploy/` | Stage 3 in containers: images, networks, limits, the rights at the broker, the routes of the gateway |
| `tests/stage3` | What only a running stage 3 can show |

`make up` starts it, and `make up STAGE=1` or `STAGE=2` the stages before from their tags. All three have the same 4 CPUs and 4 GB, see [ADR 0025](adr/0025-a-fair-comparison.md). Only the gateway is published, and the fake provider, which plays the outside world. The gateway tells the core the address of each client, see [ADR 0020](adr/0020-gateway.md).

The module payments exists in both programs until the core gives it up for good. Exactly one of them owns the rows, and a trigger refuses the writes of the other, see [ADR 0007](adr/0007-payments-leaves-first.md).

`market audit` reads two databases, which have no common moment. It looks at payments, then at the core, and at payments again. An order whose payments differ between the two looks is listed as moving and not judged. The copy of the recommendations service is read before all of that. What it lacks is then an event that the core knows of already.

## 4. Checkout as a saga

```mermaid
sequenceDiagram
  participant U as Browser
  participant O as ordering
  participant P as payments
  participant X as provider
  participant L as learning
  U->>O: POST /v1/orders (Idempotency-Key)
  O-->>U: 201 pending_payment
  U->>O: POST /v1/orders/{id}/payment
  O->>P: start(order_id, amount)
  P->>X: create charge
  O-->>U: 202 payment processing
  X-->>P: webhook captured
  P-)O: PaymentCaptured
  O-)L: OrderPaid
  L-)O: EnrolmentGranted
  U->>O: GET /v1/orders/{id}
  O-->>U: completed
```

| Failure | Result |
|---|---|
| Provider declines | `PaymentFailed`. The order stays `pending_payment` and the learner may try again |
| No payment for 30 minutes | Order `cancelled`. A capture that arrives later is refunded |
| Enrolment is impossible (course withdrawn) | `EnrolmentRejected`, then `RefundRequested`, then order `refunded` |
| Webhook is lost | Reconciliation asks the provider about payments `processing` for more than 2 minutes, and every 10 seconds while it gets no answer |
| The provider changes a payment that has ended, and its reports are lost | Rechecks find it. A captured payment that went back ends the order as `refunded`, and money for a failed one is returned |
| Event is delivered twice | The inbox table drops the second one |
| Refund arrives before the order that it belongs to | `EnrolmentRejected` with `payment_refunded`, then order `refunded` |
| Process dies between ordering and payments | The attempt ends as `failed` after a minute, and the learner may try again |
| The answer of payments gets lost | The payment may exist, so the attempt stays open until an event tells the result, or until payments says that it never heard of it |

[ADR 0009](adr/0009-checkout-choreography.md) explains the rules behind this table.

### Order states

```mermaid
stateDiagram-v2
  [*] --> pending_payment
  pending_payment --> paid: PaymentCaptured
  pending_payment --> cancelled: learner cancels or 30 min pass
  paid --> completed: EnrolmentGranted
  paid --> refund_pending: EnrolmentRejected
  completed --> refund_pending: learner asks within 14 days
  refund_pending --> refunded: PaymentRefunded
```

## 5. Data model

Money is an integer in minor units with a currency column. Ids are UUIDv7. All times are UTC.

| Table | Main columns | Rules |
|---|---|---|
| `identity.users` | id, email, password_hash, display_name, role, created_at | email unique, lower case |
| `identity.refresh_tokens` | id, user_id, family_id, token_hash, expires_at, used_at | using a used token revokes its family |
| `catalog.categories` | id, slug, name | slug unique |
| `catalog.courses` | id, slug, instructor_id, category_id, title, summary, description, level, price_minor, currency, status, rating_avg, rating_count, published_at, version | status `draft`, `published`, `withdrawn`. Full-text index on title and summary |
| `catalog.lessons` | id, course_id, position, title, body, duration_s | (course_id, position) unique |
| `ordering.cart_items` | user_id, course_id, added_at | primary key on both ids |
| `ordering.orders` | id, user_id, status, total_minor, currency, idempotency_key, request_hash, created_at, expires_at, payment_id, payment_status | (user_id, idempotency_key) unique |
| `ordering.order_lines` | order_id, course_id, title, price_minor | title and price are copied at checkout |
| `payments.payments` | id, order_id, amount_minor, currency, status, provider_ref, failure_code, updated_at | at most one open or captured payment per order (partial unique index) |
| `payments.provider_events` | provider_event_id, type, payload, received_at | primary key stops duplicates |
| `learning.enrolments` | user_id, course_id, order_id, payment_id, status, granted_at | (user_id, course_id) unique |
| `learning.progress` | user_id, lesson_id, completed_at | primary key on both ids |
| `learning.refunded_payments` | payment_id | refunds that arrived before their order |
| `learning.reviews` | id, user_id, course_id, rating, body, created_at | one per learner and course, rating 1 to 5 |
| `recommendations.courses` | id and all that a list shows, status, version, sales | local copy, filled by events. Older versions are ignored |
| `recommendations.purchases` | order_id, course_id, user_id, revoked | who bought what. Pairs are counted when somebody asks |
| `<module>.outbox` | id, type, payload, occurred_at, published_at, attempts, next_attempt_at | written with the state change. `published_at` is when the broker had it |
| `<module>.inbox` | event_id, processed_at | written with the handler's changes. Kept for 92 days, and sent events for 91 |

## 6. Events

An event goes from the outbox of its module through NATS JetStream to the inbox of each listener, see [ADR 0010](adr/0010-nats-jetstream.md). Its subject at the broker is `market.<module>.<EventName>.v1`. While somebody records traces, the envelope also has a `traceparent`, see [ADR 0024](adr/0024-traces-and-metrics.md):

```json
{
  "id": "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11",
  "type": "PaymentCaptured",
  "version": 1,
  "occurred_at": "2027-01-05T10:15:30Z",
  "source": "payments",
  "subject": "order:0193f0c2-6a10-7d52-8f1e-2a9d3c4b5e6f",
  "data": {}
}
```

| Event | `data` |
|---|---|
| `CoursePublished`, `CourseUpdated` | course_id, slug, title, summary, category, level, price_minor, currency, status, instructor_name, published_at, course_version |
| `OrderPlaced` | order_id, user_id, lines [{course_id, price_minor}], total_minor, currency |
| `OrderPaid` | order_id, payment_id, user_id, course_ids |
| `OrderCancelled` | order_id, reason (`learner`, `expired`) |
| `RefundRequested` | order_id, payment_id, reason (`learner`, `enrolment_rejected`, `order_cancelled`) |
| `PaymentCaptured`, `PaymentRefunded` | payment_id, order_id, amount_minor, currency |
| `PaymentFailed` | payment_id, order_id, failure_code |
| `EnrolmentGranted`, `EnrolmentRevoked` | user_id, order_id, course_ids |
| `EnrolmentRejected` | user_id, order_id, reason (`course_unavailable`, `already_enrolled`, `payment_refunded`) |
| `ReviewPosted` | course_id, rating_avg, rating_count |

Rules:

- Delivery is at least once. Every handler is idempotent through the inbox.
- No order is promised. Handlers that copy state ignore an older `course_version` or a lower `rating_count`, and an event about an unknown course fails and comes again.
- Adding an optional field is allowed. Anything else needs `.v2`, published next to `.v1` until no consumer is left.
- JSON Schemas live in `contracts/events/`. They list every field. A listener ignores what it does not know. Tests check both what is sent and what is read.
- An event that is older than 90 days is refused, because the note about it may be deleted, see [ADR 0006](adr/0006-outbox-and-inbox.md).
- An event counts as sent when the broker has stored it, and as handled when the transaction of the listener has committed.
- A handler that fails is asked again after 1, 2, 4 and 8 seconds, and the events behind it go on. After 5 attempts the event goes to the dead letters, and `market events replay` sends it again.

Learning keeps the `payment_id` of `OrderPaid` with each enrolment. So `PaymentRefunded` needs neither the learner nor the courses.

## 7. Strangler cut-over

Payments moves with `make cutover` and comes back with `make rollback`, while the shop goes on:

1. The service runs next to the core and waits. The command asks it first, and stops when it does not answer.
2. The rows of payments are copied while the core still works with them, and PostgreSQL collects their statistics.
3. The core stops writing payments. New payments wait for up to 5 seconds.
4. The rest is copied. Counts and checksums of both databases have to be equal, or the core goes on as before.
5. The service becomes the owner, and the gateway sends it the routes.
6. The way back is the same with the places swapped. It keeps all payments that the service has taken, and it needs no running service.

A command that dies leaves a state from which the next one goes on, in either direction, see [ADR 0021](adr/0021-cutover.md). Payments moves in one step, because two writers would break its unique index across databases.

Recommendations is simpler, because it only listens. `make cutover-recommendations SHARE=10` copies its rows from the core once, compares them, collects their statistics, and sends 10 % of the requests to the service. 50 and 100 only change the weights at the gateway, and 0 brings all requests back. The module in the core goes on listening, so both places know the same at any share, see [ADR 0023](adr/0023-recommendations-as-a-service.md).

When nobody wants to go back any more, `market retire payments` and `market retire recommendations` remove the old tables from the core. They refuse while a move is not complete or a row is missing in the service, and no migration does this by itself, see [ADR 0027](adr/0027-retiring-old-tables.md). The code of both modules stays, because stage 2 is the same program.

## 8. Failure rules

| Broken part | Expected behaviour |
|---|---|
| Recommendations is stopped or hangs | Everything else works. The gateway gives up after 300 ms, and the pages hide the block. The service catches up after its return |
| Payments is stopped | Browsing, carts and orders work. Starting a payment answers 503 `payments_unavailable` with `Retry-After`. Payments that had started finish after the restart |
| Payments hangs | The same, but starting a payment takes 8 seconds and answers 202. Nobody knows whether it started, so the order shows it as processing until payments answers again |
| A cut-over died | Payments answers 503 until somebody runs the command again. The rest works |
| NATS | Requests still commit. Outboxes grow and drain later |
| Core | Payments still accepts provider webhooks. The core hears of them after its restart |
| One database | Only the owner's routes answer 503 |
| The database of payments is lost | A backup comes back without the payments that came after it. `scripts/restore-payments.sh` asks the core which are missing and the provider what became of them. A capture that the core hears of a second time changes nothing |
| The database of the core is lost | What came after its backup is gone. Payments sends its events again, so the orders in the backup go on, and sales without an order are paid back, see the [runbook](RUNBOOK.md#the-database-of-the-core-is-lost) |

## 9. Security

| Threat | Control |
|---|---|
| Stolen refresh token | HttpOnly, Secure, SameSite=Strict cookie, rotation, reuse detection |
| Password guessing | Argon2id, 5 attempts per account and address and 100 wrong passwords per address in 15 minutes, same answer for unknown emails |
| Reading other people's orders | Ownership check in the query. A foreign id answers 404. One test calls every route as seven kinds of callers |
| One client that uses up the memory, the connections or the broker | Limits for bodies, pages, carts and slow connections, and a gate in front of large courses, see [ADR 0026](adr/0026-limits-per-client.md) |
| Price tampering | The client never sends a price |
| Forged webhooks | HMAC-SHA256 over timestamp and body, 5 minute window, provider event id stored |
| Service called directly | Only the gateway is published, and it does not route the internal calls. Core calls payments with a signed token that is valid for 30 seconds and for payments only |
| A made-up client address | The gateway replaces the header, and the core reads it on connections from the gateway only |
| A service that is broken into | It has its own database, network and user at the broker. It can send only its own events, and cannot change the streams. Recommendations can read an access token and has no key to make one |
| Script injection in course text | Markdown is rendered without raw HTML and images. The policy allows scripts and styles from the same origin only, and nothing inline |
| Other sites that send or frame requests | `SameSite=Strict` cookie, the access token in a header, `frame-ancestors 'none'` |
| Secrets in git | `.env.example` only, gitleaks in CI |

## 10. Repository layout

```text
contracts/          openapi.yaml, payments-internal.yaml, events/*.json
cmd/                one main package per program: market, payments, recommendations, fakepay
internal/           modules/<name>/{api,public,domain,store}, app/ puts them together, small shared packages
scripts/            starts a stage for the end-to-end tests, takes the code of an earlier stage out of its tag, restores payments
tools/              go.mod that pins the development tools
web/                React app
tests/              e2e/, stage3/, upgrade/. Unit, database and contract tests sit next to the code
load/               k6 scripts, the runner in measure/, protocols and result files
deploy/             Dockerfile, one Compose file per stage, compose.observe.yaml, traefik/, nats/, jaeger/, prometheus/
examples/           buy.sh, one purchase over HTTP
docs/               DESIGN.md, RUNBOOK.md, COMPARISON.md, adr/
```

## 11. Decision records to write

| No. | Decision | Default |
|---|---|---|
| 0001 | Backend stack | Go. Replaces FastAPI, decided on 2026-12-24 |
| 0002 | Stages as tags on one branch | Tags. The guideline suggests branches, which drift apart |
| 0003 | Where PostgreSQL tests run | A local container, in CI as well |
| 0004 | Payment is asynchronous in every stage | Yes |
| 0005 | Module list and who owns reviews | Section 2 |
| 0006 | Outbox and inbox instead of broker transactions | Yes |
| 0007 | Which service leaves first | Payments |
| 0008 | HTTP or events per interaction | Section 2 |
| 0009 | Choreography or an orchestrator for checkout | Choreography, with saga age as a metric |
| 0010 | NATS JetStream or Redpanda | NATS |

## 12. Operations

- `GET /healthz`: the process runs. `GET /readyz`: database and broker answer. It is a report for people: requests work without the broker, so nothing may stop sending them because of it.
- Logs are JSON. The lines of a request have its `request_id`, and its `trace_id` when there is one. The lines of a failed event have its id, its type and the module. No emails, tokens or webhook bodies.
- `make up OBSERVE=1` adds Jaeger and Prometheus, see [ADR 0024](adr/0024-traces-and-metrics.md). They are off by default. Prometheus has alerts for stuck orders, an old outbox, a listener that is behind and dead letters.
- Metrics: `http.server.request.duration` by route and status, `market.outbox.age` by module, `market.consumer.lag` by listener, `market.dead_letters`, and `market.orders.stuck` by state for orders that wait more than 5 minutes.
- `market audit`: compares orders, payments, enrolments and copies, and names the dead letters. Without the broker it compares the rest and fails, so that no script takes it for a full audit. Run it after a crash or a migration.
- `market cutover payments` and `market cutover payments rollback`: section 7. Safe to run again after any failure.
- `market cutover recommendations 10`: section 7. Any share from 0 to 100.
- `market retire payments`: section 7. Only looks. With `for good` it removes the old tables, and there is no way back.
- `market events`: lists the dead letters. `market events replay` sends them again.
- [RUNBOOK.md](RUNBOOK.md) covers a stuck order, a growing outbox, dead letters, a provider outage, a cut-over that has to go back, and the loss of a service's database.

## 13. Testing

| Question | How it is tested |
|---|---|
| Do the rules hold? | Tests call the API like a client, with a real PostgreSQL and the fake provider over real connections. A clock that the test moves replaces waiting |
| Do the code and the contract agree? | Every answer in these tests is checked against it, and requests are derived from it, see [ADR 0011](adr/0011-contract-check.md) |
| Does it survive parallel use? | Tests with parallel calls for orders, payments, webhooks, refunds, reviews and logins. All tests run with the race detector |
| Do the screens show every state? | Component tests with a mocked API: loading, empty, error and partial, and every state of a payment |
| Does a purchase work from the first page to the refund? | Ten journeys against a running stage, in a real browser or through the API, see [ADR 0017](adr/0017-end-to-end-tests.md) |
| Can everybody use it? | axe on every screen in both themes, at 360 and 1280 px, and a journey with the keyboard |
| Does it survive odd input? | Schemathesis in CI, and fuzz tests for each part that reads what a stranger sends |
| Do sender and listener agree on an event? | Every event that a test causes is checked against its schema, and the example of each schema goes through each listener's type |
| Does every order come to rest? | A test for each row of the failure table and for events in the wrong order, and 200 random runs with faults of the provider, the webhooks, the broker, the databases and the payments service, and with moves that die, each with an audit |
| Can an event get lost or count twice? | Tests stop a relay in the middle, deliver twice, also after months, let two processes compete, cut the line to the broker, and kill a broker while events are on their way |
| Do the services work as services? | The same tests run a second time with payments and recommendations in their own databases and broker connections. Others lose the question or the answer of a call, and each service runs alone in a test without any core |
| Does the copy of recommendations keep up? | Both places have to give the same answers after events before, during and after the copy, and after a break of the service. With as many rows as the measurement has, the first request after the copy has to use the index |
| Does a move of payments keep every payment? | The command is stopped after each of its steps, in both directions, with a webhook and a new payment in between. Learners pay during a move, and 50 new payments survive the way back |
| Is a purchase lost when servers die? | In a running stage 3 a crowd buys courses while databases, broker and programs restart or are killed, while a second core comes, takes its half of the requests and goes, and while cut-overs die. Afterwards the money at the provider is compared with every order |
| Does an outage stay where it is? | Containers are stopped and paused in a running stage 3 while a learner browses, orders and pays |
| Does a module keep to its own tables? | Each role asks for a row of every table and is refused outside of its schema |
| Does the data of stage 1 survive? | The real stage 1 writes it, and it is compared after the migration, see [ADR 0018](adr/0018-schemas-and-migration.md) |
| Does it stop cleanly? | A test stops the process during an open request and a round of the worker |
| How do the stages compare? | One command runs the same load against each of them, see [load/README.md](../load/README.md). [COMPARISON.md](COMPARISON.md) has the numbers, and explains the two largest gaps |

## 14. What changes with more load

These are the places to look at first. The [comparison](COMPARISON.md#what-limits-stage-3) shows which of them a stage 3 on one computer meets before the others:

- A request that gives up must not cost a database connection. pgx closes the connection of a canceled query, and new sessions are the most expensive thing to ask of a full database. Stage 3 cancels the query and keeps the connection.
- Course search and "bought together" read more rows with every sale. The next step is a table of pairs that events fill.
- A popular course is one row that every sale of it locks. Counting sales in a table of their own would remove that queue.
- One process settles payments one after the other. More processes share the work already, because they skip rows that are locked.
- Every event is an insert and two updates in PostgreSQL, and an insert for each listener. The tables keep three months of them. With many more events, partitions by month are the next step.
- A second core gets half of the requests, and it takes over when the first one dies, see [ADR 0020](adr/0020-gateway.md). `docker compose up --scale core=2` starts it. All cores share one database, so that is the next limit.
- Password hashes take one processor core each. Logins are the first thing that needs more machines.
