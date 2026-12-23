# 0001. Python with FastAPI, SQLAlchemy and PostgreSQL

Status: accepted, 2026-12-23

## Context

One stack has to carry a monolith, a modular monolith and small services, so that the stages differ in architecture only.

## Decision

Python 3.12, FastAPI, SQLAlchemy 2 and Alembic on PostgreSQL. Endpoints and database access are synchronous: FastAPI runs them in its thread pool. HTTP calls and the test client use `httpx2`, because Starlette deprecated `httpx` for its test client.

## Consequences

- Transactions read top to bottom, without `await` between statements.
- One process serves at most as many requests at once as it has threads (40) and database connections (`MARKET_DB_POOL_SIZE`). More load means more processes.
- PostgreSQL features such as `SKIP LOCKED`, partial indexes and full-text search are used freely. No other database works.
