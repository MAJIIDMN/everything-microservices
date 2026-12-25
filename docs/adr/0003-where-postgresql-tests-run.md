# 0003. PostgreSQL tests run in a local container and in CI

Status: accepted, 2026-12-23. Updated for Go on 2026-12-24

## Context

The behaviour that matters here (locks, unique indexes, `SKIP LOCKED`) exists only in PostgreSQL. Replacing it with SQLite or mocks would test something that is never shipped.

## Decision

Tests that need PostgreSQL skip themselves when `MARKET_TEST_DATABASE_URL` is not set. `make test-pg` sets it. `make db-up` starts a throwaway `postgres:17-alpine` container on 127.0.0.1:18433 with its data in memory. CI runs the same command. The tests of each package create their own databases, run the migrations and drop them afterwards. The API tests use four, so that four tests run at the same time.

## Consequences

- `make test` stays free of Docker and covers what needs no database.
- `make test-pg` runs all tests, also those without a database. It can run several times in parallel.
- The container has `fsync` off. It is unfit for measurements.
- Its password is hashed once and not 4096 times (`scram_iterations=1`), because the tests log in thousands of times. A wrong password is still refused.
