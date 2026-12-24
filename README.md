# everything-microservices

One online course shop, moved from a monolith to microservices, to show what each step costs and what it buys.

The HTTP contract, the frontend and the end-to-end tests stay the same in all three stages: a monolith, a modular monolith, and microservices.

> [!NOTE]
> The backend of stage 1, the monolith, works. The frontend is being built, and stages 2 and 3 are plans in the [design](docs/DESIGN.md).

This is a purchase over HTTP, with a payment provider that moves no money ([examples/buy.sh](examples/buy.sh)):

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
make db-up               # throwaway PostgreSQL on 127.0.0.1:18433
cp .env.example .env     # then replace the secrets
```

`openssl rand -hex 32` makes a secret. `MARKET_WEBHOOK_SECRET` and `FAKEPAY_WEBHOOK_SECRET` have to be equal.

Start both processes, each in its own terminal, and buy a course in a third one:

```bash
make run-provider  # the fake payment provider on 127.0.0.1:18081
make run           # migrations, then the application on http://127.0.0.1:18080
examples/buy.sh    # prints the lines above
```

`make db-down` removes the database with its data.

## How it works

```mermaid
flowchart LR
  C[Client] -->|HTTP| A
  subgraph M[one process, cmd/market]
    A[api] --> S[service]
    W[worker] --> S
    S --> Q[store]
  end
  Q --> D[(PostgreSQL)]
  S -->|charge, refund| F[fakepay]
  F -->|signed webhook| A
```

A payment is stored before the provider is called, and its result arrives later. If the webhook is lost, the worker asks. If the course cannot be delivered, the worker sends the money back. [ADR 0013](docs/adr/0013-provider-calls.md) explains why.

Start reading at [internal/service/payments.go](internal/service/payments.go). The packages are listed in the [design](docs/DESIGN.md#stage-1-as-built).

## Use the API

Everything is under `/v1`. Sign in with `POST /v1/auth/register` or `/v1/auth/login`, then send `Authorization: Bearer ACCESS_TOKEN`. The token lasts 15 minutes.

| Area | Paths |
|---|---|
| Catalogue, reviews, recommendations | `/courses`, `/categories`, `/recommendations` |
| Cart, orders, payments, refunds | `/cart`, `/orders` |
| Library and progress | `/library` |
| Writing courses | `/instructor/courses` |

The running application serves its contract at `/openapi.yaml`. [API_CONTRACT.md](contracts/API_CONTRACT.md) holds the rules a schema cannot express: errors, polling, and the test cards `tok_ok`, `tok_declined`, `tok_slow` and `tok_lost_webhook`.

The settings are environment variables. [.env.example](.env.example) lists all of them with their defaults.

## Results

| What | Value | How to get it |
|---|---|---|
| Operations of the contract that exist and are checked | 33 of 33 | `make test-pg` |
| Test functions, all run with the race detector | 149 | `make test-pg` |
| Statements covered, without generated code | 92 % | `go test -coverpkg=./internal/...,./cmd/market -coverprofile=cover.out ./...` |
| Latency, throughput, memory | To be determined | Measured at the end, on all three stages, with the same load and limits |

## Limitations

- The provider is fake and keeps its charges in memory. Real payments are not planned.
- One currency (USD), no free courses, and a withdrawn course does not come back.
- An access token stays valid for up to 15 minutes after a logout.
- Behind a proxy all clients share one address, so the limits for login and registration count them together.

More limits, and what changes with more load, are in the [design](docs/DESIGN.md#14-what-changes-with-more-load).

## Roadmap

1. A React frontend for stage 1, with types generated from the contract.
2. Stage 2: modules with their own database schemas, connected by events through an outbox.
3. Stage 3: payments and recommendations as services, with NATS JetStream and a gateway.
4. The same load test on every stage, and a comparison.

## Develop

```bash
make lint test  # needs no database
make test-pg    # all tests, needs `make db-up`
make fuzz       # generated requests, needs uv as well
make generate   # after a change in internal/store/queries
```

The decisions and their consequences are in [docs/adr/](docs/adr/).
