# everything-microservices

One online course shop, moved from a monolith to microservices, to show what each step costs and what it buys.

The HTTP contract, the frontend and the end-to-end tests stay the same in all three stages: a monolith, a modular monolith, and microservices.

> [!NOTE]
> `main` is on its way from stage 2 to stage 3. The six modules start in one process. `make cutover` moves payments out of it, into a service with its own database behind a gateway. Stage 1, the monolith, stays at the tag `stage-1-monolith`, and stage 2, the modular monolith, at `stage-2-modular`. The plan is in the [design](docs/DESIGN.md).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/lesson-dark.png">
  <img src="docs/images/lesson-light.png" alt="A lesson of the course Git without fear. One of three lessons is marked as done, and a form asks for a review.">
</picture>

A learner can search, buy, study, review and ask for a refund. This is a purchase over HTTP, with a payment provider that moves no money ([examples/buy.sh](examples/buy.sh)):

```text
The card is declined
{"order":"pending_payment","payment":"failed"}
Another card works
{"order":"completed","payment":"captured"}
The learner wants the money back
{"order":"refunded","payment":"refunded"}
```

## Quick start

You need [Go](https://go.dev/dl/) 1.26.5 or newer, [Node.js](https://nodejs.org/) 24.15 or newer with [pnpm](https://pnpm.io/installation), `make`, a C compiler (for the race detector) and Docker. The example also uses `curl`, `jq` and `uuidgen`.

```bash
make setup               # download the modules and packages, build the pinned tools into bin/
make web                 # build the frontend into web/dist
make db-up               # throwaway PostgreSQL on 127.0.0.1:18433, NATS on 18422
cp .env.example .env     # then replace the secrets
```

`openssl rand -hex 32` makes a secret. `MARKET_WEBHOOK_SECRET` and `FAKEPAY_WEBHOOK_SECRET` have to be equal.

Start both processes, each in its own terminal, and fill the shop in a third one:

```bash
make run-provider  # the fake payment provider on 127.0.0.1:18081
make run           # migrations, then the application on http://127.0.0.1:18080
make seed          # ten courses, a learner and an instructor. Prints their passwords
```

`make db-down` removes the database and the broker with their data.

### All of stage 3 in containers

This needs Docker, and `make setup` for the pages. It builds the images, makes secrets in `deploy/.env` and starts the core, the payments service, their databases, the broker and the gateway:

```bash
make up        # http://127.0.0.1:18080, then `make seed` as above
make cutover   # payments moves into its service while the shop goes on
make rollback  # and back into the core, with all payments that were made in the meantime
make down
```

A cut-over compares both databases before it opens the new one. If it is interrupted, run it again: it goes on from where it was, see [ADR 0021](docs/adr/0021-cutover.md).

> [!WARNING]
> HTTPS is not part of this local setup, so the ports are open on `127.0.0.1` only. Passwords and tokens would travel in the open anywhere else.

## How it works

```mermaid
flowchart LR
  B[Browser] -->|pages, /v1| G[Traefik]
  G --> C
  G -->|webhook| P[payments service]
  subgraph C[core, one process]
    ID[identity] ~~~ CA[catalog] ~~~ LE[learning] ~~~ RE[recommendations]
    OR[ordering] --> CA
    LE --> CA
  end
  OR -->|start payment| P
  C --> CD[(core)]
  P --> PD[(payments)]
  C <-->|events| N([NATS JetStream])
  P <-->|events| N
  P -->|charge, refund| F[fakepay]
  F -->|signed webhook| G
```

This is stage 3 after `make cutover`. Before it, and with `make run`, the core does the payments itself with the same code.

A payment is stored before the provider is called, and its result arrives later. If the webhook is lost, the worker asks. If the course cannot be delivered, the worker sends the money back. [ADR 0013](docs/adr/0013-provider-calls.md) explains why.

The pages are a static React build that only knows the contract, so the later stages keep it as it is. All tabs share one session, see [ADR 0016](docs/adr/0016-one-session-for-all-tabs.md).

If payments does not answer, browsing and carts go on. A call without an answer may still have taken the money, so the order stays open until payments can tell, see [ADR 0007](docs/adr/0007-payments-leaves-first.md).

The six modules talk through a few calls and through events. `make lint` refuses any other import between them, and PostgreSQL refuses a query on the tables of another module.

An event is written together with the change that it tells, and a relay brings it to the broker, which gives it to the other modules. An event that a module fails on five times waits in the dead letters until `make events-replay`, see [ADR 0010](docs/adr/0010-nats-jetstream.md). No transaction spans a purchase. When a course cannot be delivered, new events send the money back, see [ADR 0009](docs/adr/0009-checkout-choreography.md). `make audit` compares what the modules know about every purchase.

Start reading at [the purchase as ordering sees it](internal/modules/ordering/domain/saga.go), or at [web/src/app.tsx](web/src/app.tsx) for the pages. The packages are listed in the [design](docs/DESIGN.md#stage-2-as-built), and those that are new in stage 3 [below them](docs/DESIGN.md#stage-3-as-built-so-far).

## Use the API

Everything is under `/v1`. Sign in with `POST /v1/auth/register` or `/v1/auth/login`, then send `Authorization: Bearer ACCESS_TOKEN`. The token lasts 15 minutes.

| Area | Paths |
|---|---|
| Catalogue, reviews, recommendations | `/courses`, `/categories`, `/recommendations` |
| Cart, orders, payments, refunds | `/cart`, `/orders` |
| Library and progress | `/library` |
| Writing courses | `/instructor/courses` |

### Write and publish a course

There are no pages for instructors. These calls work in `bash` against `make run`, and need `curl` and `jq`:

```bash
api=http://127.0.0.1:18080/v1

# An account that may write courses. Take a password of your own.
token=$(curl -s $api/auth/register --json '{
  "email": "writer@example.com", "password": "a long password", "display_name": "Your name",
  "role": "instructor"}' | jq -r .access_token)

# A draft. Only its instructor can see it.
course=$(curl -s $api/instructor/courses -H "Authorization: Bearer $token" --json '{
  "title": "Read a map", "summary": "Find your way without a phone",
  "description": "Three short walks with a **paper map**.",
  "category": "photography", "level": "beginner", "price_minor": 1900,
  "lessons": [{"title": "Contour lines", "body": "Lines that are close mean a steep slope.", "duration_s": 300}]
}' | jq -r .id)

# On sale. The answer holds the slug of its page, /courses/SLUG.
curl -s -X POST $api/instructor/courses/$course/publish -H "Authorization: Bearer $token" | jq '{status, slug}'
```

`PUT /instructor/courses/ID` changes a course. It needs the `version` that you read, so two editors cannot overwrite each other. `POST /instructor/courses/ID/withdraw` ends the sale for good, and owners keep the course.

The running application serves its contract at `/openapi.yaml`. [API_CONTRACT.md](contracts/API_CONTRACT.md) holds the rules a schema cannot express: errors, polling, and the test cards `tok_ok`, `tok_declined`, `tok_slow` and `tok_lost_webhook`.

The settings are environment variables. [.env.example](.env.example) lists all of them with their defaults.

## Results

| What | Value | How to get it |
|---|---|---|
| Operations of the contract that exist and are checked | 33 of 33 | `make test-pg` |
| Test functions, all run with the race detector | 225 | `make test-pg test-stage3` |
| Random purchases with faults, without a mismatch afterwards | 200 of 200 | `make test-faults` |
| Requests that failed while stage 1 became stage 2 | 0, without the restart between the two | `make test-upgrade` |
| Component and unit tests of the frontend | 96 | `make test-web` |
| End-to-end tests, with ten journeys and axe on every screen | 21 | `make e2e` |
| JavaScript of the first page, compressed | 159 KB, the limit is 200 | `make web` |
| Statements covered, without generated code | 90 % | `go test -coverpkg=./internal/...,./cmd/market,./cmd/payments -coverprofile=cover.out ./...` |
| Latency, throughput, memory | To be determined | Measured at the end, on all three stages, with the same load and limits |

## Limitations

- The provider is fake and keeps its charges in memory. Real payments are not planned.
- There are no pages for instructors, and the pages are tested in Chromium only.
- One currency (USD), no free courses, and a withdrawn course does not come back.
- An access token stays valid for up to 15 minutes after a logout.
- There is no HTTPS. A real deployment needs a certificate at the gateway.

More limits, and what changes with more load, are in the [design](docs/DESIGN.md#14-what-changes-with-more-load).

## Roadmap

1. Stage 3: payments and recommendations as services behind a gateway.
2. The same load test on every stage, and a comparison.

## Develop

```bash
make lint test     # needs no database
make test-pg       # all tests, needs `make db-up`
make test-service  # the application again, with payments in its own service
make test-faults   # 200 random runs with faults
make test-upgrade  # stage 1 becomes stage 2 while it serves, needs its tag
make fuzz          # generated requests, needs uv as well
make e2e           # journeys against a fresh stage 3, with payments in both places
make test-stage3   # the gateway, the networks and an outage of payments in a fresh stage 3
make generate      # after a change in the SQL of a module
```

The decisions and their consequences are in [docs/adr/](docs/adr/).
