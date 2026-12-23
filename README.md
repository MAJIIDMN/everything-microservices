# everything-microservices

One online course marketplace, moved from a monolith to a modular monolith to microservices, to show what each step costs and what it buys. The HTTP contract, the frontend and the end-to-end tests stay the same in all three stages.

> [!NOTE]
> Work in progress. The backend of stage 1 (the monolith) works: accounts, catalogue, cart, payments through a fake provider, refunds, library, reviews and recommendations. There is no frontend yet, and stages 2 and 3 are plans in the [design](docs/DESIGN.md).

## Quick start

You need [uv](https://docs.astral.sh/uv/), `make` and Docker.

```bash
make setup      # install the pinned versions
make lint test  # checks that need no database
make db-up      # throwaway PostgreSQL on 127.0.0.1:18432
make test-pg    # tests against it
```

To run the application, copy `.env.example` to `.env` and replace the secrets. `openssl rand -hex 32` makes one. The two webhook secrets have to be equal. Then start both processes:

```bash
make run-provider  # fake payment provider on 127.0.0.1:18081, in its own terminal
make run           # migrations, then the API on 127.0.0.1:18080
curl http://127.0.0.1:18080/v1/categories
```

`make db-down` removes the database with its data.

## Results

Latency and throughput are to be determined: they are measured at the end, on all three stages, with the same load and the same limits.

## Where to read next

- [contracts/openapi.yaml](contracts/openapi.yaml) is the contract every stage serves. [API_CONTRACT.md](contracts/API_CONTRACT.md) holds the rules a schema cannot express.
- [docs/DESIGN.md](docs/DESIGN.md) describes the three stages, the data model and the failure rules.
- [docs/adr/](docs/adr/) records the decisions and their consequences.
