.PHONY: setup lint format test test-pg db-up db-down migrate run run-provider

PG_CONTAINER := everything-ms-pg
PG_PORT := 18432
unexport PYTHONPATH

setup: ## Install the pinned versions
	uv sync --locked

lint: ## Style, formatting and types
	uv run --locked ruff check .
	uv run --locked ruff format --check .
	uv run --locked mypy

format:
	uv run --locked ruff check --fix .
	uv run --locked ruff format .

test: ## Everything that needs no PostgreSQL
	uv run --locked pytest -q -m "not pg"

test-pg: ## Needs `make db-up`, or MARKET_TEST_DATABASE_URL
	uv run --locked pytest -q -m pg

# The data lives in memory and is gone after `make db-down`.
db-up: ## Throwaway PostgreSQL on 127.0.0.1:18432
	docker run --detach --rm --name $(PG_CONTAINER) --memory 512m \
		--publish 127.0.0.1:$(PG_PORT):5432 --tmpfs /var/lib/postgresql/data:size=300m \
		--env POSTGRES_USER=market --env POSTGRES_PASSWORD=throwaway --env POSTGRES_DB=market \
		postgres:17-alpine -c fsync=off -c max_connections=200
	timeout 30 sh -c 'until docker exec $(PG_CONTAINER) pg_isready -q -h 127.0.0.1 -U market; do sleep 0.3; done'

db-down:
	docker stop $(PG_CONTAINER)

migrate: ## Needs a .env file, see .env.example
	uv run --locked python -m market.migrations

run: migrate
	uv run --locked uvicorn --factory market.main:create_app --host 127.0.0.1 --port 18080 --no-access-log

run-provider: ## The fake payment provider, next to `make run`
	uv run --locked uvicorn --factory fakepay.app:create_app --host 127.0.0.1 --port 18081 --no-access-log
