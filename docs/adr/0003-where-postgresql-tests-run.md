# 0003. PostgreSQL tests run in a local container and in CI

Status: accepted, 2026-12-23

## Context

The behaviour that matters here (locks, unique indexes, `SKIP LOCKED`) exists only in PostgreSQL. Replacing it with SQLite or mocks would test something that is never shipped.

## Decision

Tests that need PostgreSQL carry the marker `pg`. `make db-up` starts a throwaway `postgres:17-alpine` container on 127.0.0.1:18432 with its data in memory. CI uses a service container on the same port. Each test process creates its own database, runs the migrations and drops it afterwards.

## Consequences

- `make test` stays free of Docker and covers what needs no database.
- `make test-pg` can run several times in parallel.
- The container has `fsync` off. It is unfit for measurements.
