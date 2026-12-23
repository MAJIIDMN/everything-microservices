# 0001. Go with the standard library, pgx, sqlc and PostgreSQL

Status: accepted, 2026-12-24. Replaces the first version of this record, which chose Python with FastAPI. That version of stage 1 stays on the branch `python-stage-1`.

## Context

One stack has to carry a monolith, a modular monolith and small services, so that the stages differ in architecture only. The first purpose of the project is to learn how these architectures work, so a framework should hide little of it. Small services also gain from a fast start and a small memory footprint.

## Decision

Go, with the standard library first: `net/http` for routing, `log/slog` for logs. Migrations are plain SQL files. Queries are plain SQL too, and `sqlc` generates typed Go functions from them.

| Module | Why it is needed |
|---|---|
| `github.com/jackc/pgx/v5` | PostgreSQL driver and connection pool. The standard library has none |
| `github.com/google/uuid` | UUIDv7 ids. The standard library cannot make them |
| `github.com/golang-jwt/jwt/v5` | Signs and checks access tokens. Hand-written checks of tokens go wrong easily |
| `golang.org/x/crypto` | Argon2id for passwords. The standard library has only PBKDF2 |
| `golang.org/x/text` | Splits "é" into "e" and an accent, for readable addresses of courses. `pgx` needs it too |
| `github.com/santhosh-tekuri/jsonschema/v6` | Tests only. Checks answers against the contract |
| `github.com/goccy/go-yaml` | Tests only. Reads the contract |

Tools are pinned in `tools/go.mod`, apart from the application, and `make setup` builds them into `bin/`: `sqlc`, `staticcheck`, `govulncheck`.

## Consequences

- There is no framework to learn, and none that generates the OpenAPI document. [ADR 0011](0011-contract-check.md) describes how the contract is checked instead.
- Each request has its own goroutine. Transactions read top to bottom, and the database pool limits how many run at once.
- `sqlc` cannot build a query from optional parts. A list with several sort orders needs one query for each.
- PostgreSQL features such as `SKIP LOCKED`, partial indexes and full-text search are used freely. No other database works.
