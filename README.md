# everything-microservices

One online course shop, moved from a monolith to microservices, to show what each step costs and what it buys.

Learn how a monolith becomes microservices by running all three versions of the same shop. The HTTP contract and the end-to-end tests did not change between them, so every difference you see is the architecture.

[Quick start](#quick-start) · [How it works](#how-it-works) · [Use the API](#use-the-api) · [Comparison](docs/COMPARISON.md) · [Develop](#develop) · [License](#license)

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

## The three stages

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Shape | One program, one database | One program of six modules, each with its own tables | Three programs with a database each, a broker and a gateway |
| A purchase | One transaction for payment and course | Four events between modules | The same events through a broker, and one HTTP call |
| Containers that serve the shop | 2 | 2 | 9 |
| What it shows | How simple it was | That the borders are most of the work, and need no network | What the network adds |
| Its code | tag `stage-1-monolith` | tag `stage-2-modular` | this branch |

What got worse on the way:

- Stage 1 could join orders and payments in one query. Now `market audit` has to compare databases that have no common moment.
- A learner pays and does not see the course at once. The page asks until the events have arrived.
- Nine containers can fail one by one, and [each case](docs/DESIGN.md#8-failure-rules) needs an answer. The [runbook](docs/RUNBOOK.md) has the six that need a person.
- The recommendations service stores courses and purchases a second time, and both places handle every event.

What got better: payments and recommendations can stop, and the learners go on browsing. A change of payments restarts one small program, and the other eight containers keep running.

Measured on one laptop, with the same 4 CPUs and 4 GB for each stage. Stage 3 pays for its parts on this one computer, and what it could gain from several computers is not in these numbers:

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse at 40 visitors/s, p95 | 5.88 ms | 5.29 ms | 32.4 ms |
| Highest rate held | 153 visitors/s | 153 visitors/s | 50 visitors/s |
| From the click on pay to the course, p95 | 296 ms | 347 ms | 398 ms |
| Browsing that fails while payments is away for a minute | payments cannot stop alone | payments cannot stop alone | 0 % |
| Memory at rest | 51.7 MB | 89.6 MB | 238 MB |
| Start until ready | 5.06 s | 5.10 s | 11.1 s |

Stage 3 stops at 50 visitors/s because the database of recommendations has used up its share of the CPU, and the gateway then leaves recommendations out. By response time alone it holds 98. The [comparison](docs/COMPARISON.md) has all numbers with their ranges, and explains [what limits stage 3](docs/COMPARISON.md#what-limits-stage-3). Moving recommendations into their service during traffic costs 1.61 % of their answers, and no request to browse.

## Quick start

You need Docker, [Go](https://go.dev/dl/) 1.26.5 or newer, [Node.js](https://nodejs.org/) 24.15 or newer with [pnpm](https://pnpm.io/installation), and `make`. Start stage 3:

```bash
make setup    # download the modules and packages, build the pinned tools into bin/
make up       # http://127.0.0.1:18080, about four minutes the first time
make seed     # ten courses, a learner and an instructor. Prints their passwords
```

Sign in as the learner and buy a course. The payment provider is fake and moves no money.

Then move two modules out of the core while the shop goes on:

```bash
make cutover                           # payments goes into its service
make cutover-recommendations SHARE=10  # 10 % of the requests for recommendations go to theirs
make rollback                          # payments comes back, with all payments made in the meantime
```

A cut-over compares both databases before it opens the new one. If it is interrupted, run it again: it goes on from where it was, see [ADR 0021](docs/adr/0021-cutover.md). `go run ./cmd/market help` lists every command of an operator, and the [runbook](docs/RUNBOOK.md) says when to use which.

`make down` stops everything. `make up STAGE=1` and `make up STAGE=2` start the stages before, from their tags, with the same page at the same address. Run `make down` between two stages.

To see where a purchase spends its time, start with `make up OBSERVE=1` after a `make cutover` and open Jaeger on `http://127.0.0.1:18086`: one trace leads from the gateway over the core, payments and the broker to the end of the order.

> [!WARNING]
> HTTPS is not part of this local setup, so the ports are open on `127.0.0.1` only. Passwords and tokens would travel in the open anywhere else.

<details>
<summary>Run the application without containers of its own</summary>

This is quicker while you change the code. It needs a C compiler for the race detector of the tests, and `openssl`.

```bash
make web                 # build the frontend into web/dist
make db-up               # throwaway PostgreSQL on 127.0.0.1:18433, NATS on 18422
cp .env.example .env     # then replace the secrets
```

`openssl rand -hex 32` makes a secret. `MARKET_WEBHOOK_SECRET` and `FAKEPAY_WEBHOOK_SECRET` have to be equal. Start both processes, each in its own terminal:

```bash
make run-provider  # the fake payment provider on 127.0.0.1:18081
make run           # migrations, then the application on http://127.0.0.1:18080
```

`make db-down` removes the database and the broker with their data.

</details>

## How it works

```mermaid
flowchart LR
  B[Browser] -->|pages, /v1| G[Traefik]
  G --> C
  G -->|webhook| P[payments service]
  G -->|recommendations| R[recommendations service]
  subgraph C[core, one process]
    ID[identity] ~~~ CA[catalog] ~~~ LE[learning]
    OR[ordering] --> CA
    LE --> CA
  end
  OR -->|start payment| P
  C --> CD[(core)]
  P --> PD[(payments)]
  C <-->|events| N([NATS JetStream])
  P <-->|events| N
  R --> RD[(recommendations)]
  N -->|events| R
  P -->|charge, refund| F[fakepay]
  F -->|signed webhook| G
```

This is stage 3 after both cut-overs. Before them, and with `make run`, the core does all of it with the same code.

A payment is stored before the provider is called, and its result arrives later. If the webhook is lost, the worker asks. If the course cannot be delivered, the worker sends the money back. [ADR 0013](docs/adr/0013-provider-calls.md) explains why.

The pages are a static React build that only knows the contract, so every stage can serve them. All tabs share one session, see [ADR 0016](docs/adr/0016-one-session-for-all-tabs.md).

If recommendations does not answer within 300 ms, the page leaves them out. If payments does not answer, browsing and carts go on. A call without an answer may still have taken the money, so the order stays open until payments can tell, see [ADR 0007](docs/adr/0007-payments-leaves-first.md).

The six modules talk through a few calls and through events. `make lint` refuses any other import between them, and PostgreSQL refuses a query on the tables of another module.

An event is written together with the change that it tells, and a relay brings it to the broker, which gives it to the other modules. An event that a module fails on five times waits in the dead letters until `make events-replay`, see [ADR 0010](docs/adr/0010-nats-jetstream.md). No transaction spans a purchase. When a course cannot be delivered, new events send the money back, see [ADR 0009](docs/adr/0009-checkout-choreography.md). `market audit` compares what the modules know about every purchase.

Start reading at [the purchase as ordering sees it](internal/modules/ordering/domain/saga.go), or at [web/src/app.tsx](web/src/app.tsx) for the pages. The packages are listed in the [design](docs/DESIGN.md#stage-2-as-built), and those that are new in stage 3 [below them](docs/DESIGN.md#stage-3-as-built).

## Use the API

Everything is under `/v1`. Sign in with `POST /v1/auth/register` or `/v1/auth/login`, then send `Authorization: Bearer ACCESS_TOKEN`. The token lasts 15 minutes.

| Area | Paths |
|---|---|
| Catalogue, reviews, recommendations | `/courses`, `/categories`, `/recommendations` |
| Cart, orders, payments, refunds | `/cart`, `/orders` |
| Library and progress | `/library` |
| Writing courses | `/instructor/courses` |

### Write and publish a course

There are no pages for instructors. These calls work in `bash` against `make up` or `make run`, and need `curl` and `jq`:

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
| Test functions in Go, all run with the race detector | 325 | `make test-pg test-stage3 test-cores test-failures` |
| Random purchases with faults, without a mismatch afterwards | 200 of 200 | `make test-faults` |
| Requests that failed while stage 1 became stage 2 | 0, without the restart between the two | `make test-upgrade` |
| Component and unit tests of the frontend | 121 | `make test-web` |
| End-to-end tests, with eleven journeys and axe on every screen | 23 | `make e2e` |
| JavaScript of a visit that starts on the first page, compressed | 119 KB, the limit is 130 | `make web` |
| The same for the largest page, a course | 156 KB, the limit is 165 | `make web` |
| Statements covered, without generated code | 88 % | `go test -coverpkg=./internal/...,./cmd/market,./cmd/payments,./cmd/recommendations -coverprofile=cover.out ./...` |
| Runs of the comparison that count | 75 of 75, see [the comparison](docs/COMPARISON.md) | `make measure PROTOCOL=load/protocol-night.json` |

## Limitations

- The provider is fake and keeps its charges in memory. Real payments are not planned.
- There are no pages for instructors, and `make e2e` tests the pages in Chromium only. `make e2e-browsers` runs the same tests in Firefox and WebKit.
- One currency (USD), no free courses, and a withdrawn course does not come back.
- An access token stays valid for up to 15 minutes after a logout.
- There is no HTTPS. A real deployment needs a certificate at the gateway. Without one, Safari signs you out when you reload a page, because it does not keep the cookie.

More limits, and what changes with more load, are in the [design](docs/DESIGN.md#14-what-changes-with-more-load).

## Compare the stages yourself

Every stage gets 4 CPUs and 4 GB for all of its containers, the same 200,000 orders and the same visitors. `make measure PROTOCOL=load/protocol-night.json` takes about six hours, and `make comparison PROTOCOL=load/protocol-night.json` writes [the comparison](docs/COMPARISON.md) from the results. [load/README.md](load/README.md) tells how, and [ADR 0025](docs/adr/0025-a-fair-comparison.md) what is fair about it and what is not.

## Develop

```bash
make lint test     # needs no database
make test-pg       # all tests, needs `make db-up`
make test-service  # the application again, with payments and recommendations in their services
make test-faults   # 200 random runs with faults
make test-upgrade  # stage 1 becomes stage 2 while it serves, needs its tag
make fuzz          # generated requests, needs uv as well
make e2e           # journeys against a fresh stage 3, with payments in both places
make test-stage3   # the gateway, the networks, traces and outages in a fresh stage 3
make test-cores    # a second core comes and goes, and routes change, while a crowd buys courses
make test-failures # servers restart or die while a crowd buys courses
make fuzz-parsers  # random bytes for everything that reads input
make scan          # scanners for packages, containers and code
make test-load     # reads the load scripts without sending anything
make generate      # after a change in the SQL of a module
```

The decisions and their consequences are in [docs/adr/](docs/adr/). Two to start with: [which service leaves first](docs/adr/0007-payments-leaves-first.md) and [why there is no transaction over a purchase](docs/adr/0009-checkout-choreography.md).

### CI

A push starts nothing on GitHub. All checks are `make` targets and run on your computer. Before a push, run what [ci.yml](.github/workflows/ci.yml) lists, in a clean clone:

```bash
make setup
make -j2 --output-sync lint-go lint-web
make test vuln web test-load test-alerts
make db-up
make test-pg test-service test-upgrade fuzz test-faults
make db-down
make e2e test-stage3 test-cores test-failures  # each starts a stage 3 of its own
```

Both workflows can still be started by hand on the Actions page of a copy on GitHub. [slow.yml](.github/workflows/slow.yml) holds the checks that take longer.

## Questions and mistakes

Open an [issue](https://github.com/MAJIIDMN/everything-microservices/issues). For a number that you doubt, name its result file in [load/results](load/results).

## License

[MIT](LICENSE), copyright 2026 MAJIIDMN.
