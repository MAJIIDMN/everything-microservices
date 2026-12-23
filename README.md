# everything-microservices

One online course marketplace, moved from a monolith to a modular monolith to microservices, to show what each step costs and what it buys. The HTTP contract, the frontend and the end-to-end tests stay the same in all three stages.

> [!NOTE]
> Work in progress. The backend of stage 1 is being rebuilt in Go. A complete version in Python is on the branch `python-stage-1`. Stages 2 and 3 are plans in the [design](docs/DESIGN.md).

## Quick start

You need [Go](https://go.dev/dl/) 1.26.5 or newer, `make`, a C compiler and Docker.

```bash
make setup      # download the modules, build the pinned tools into bin/
make lint test  # checks that need no database
make db-up      # throwaway PostgreSQL on 127.0.0.1:18433
make test-pg    # all tests, with the database
```

`make db-down` removes the database with its data.

## Results

Latency and throughput are to be determined: they are measured at the end, on all three stages, with the same load and the same limits.

## Where to read next

- [contracts/openapi.yaml](contracts/openapi.yaml) is the contract every stage serves. [API_CONTRACT.md](contracts/API_CONTRACT.md) holds the rules a schema cannot express.
- [docs/DESIGN.md](docs/DESIGN.md) describes the three stages, the data model and the failure rules.
- [docs/adr/](docs/adr/) records the decisions and their consequences.
