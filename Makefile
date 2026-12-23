.PHONY: setup lint format vuln test test-pg db-up db-down run

PG_CONTAINER := everything-ms-go-pg
PG_PORT := 18433
# Use the installed Go. Without this, a dependency could make Go download another version.
export GOTOOLCHAIN := local
export MARKET_TEST_DATABASE_URL ?= postgres://market:throwaway@127.0.0.1:$(PG_PORT)/market

setup: ## Download the modules and build the pinned tools into bin/
	go mod download
	go build -C tools -o ../bin/ tool

lint: ## Formatting, suspicious code and an untidy go.mod
	test -z "$$(gofmt -l . | tee /dev/stderr)"
	go mod tidy -diff
	go vet ./...
	bin/staticcheck ./...

format:
	gofmt -w .

vuln: ## Known vulnerabilities in the code that is used. An old patch version of Go counts too
	bin/govulncheck ./...

test: ## Everything that needs no PostgreSQL
	MARKET_TEST_DATABASE_URL= go test -race ./...

test-pg: ## All tests. Needs `make db-up`, or MARKET_TEST_DATABASE_URL
	go test -race -count=1 ./...

# The data lives in memory and is gone after `make db-down`.
db-up: ## Throwaway PostgreSQL on 127.0.0.1:18433
	docker run --detach --rm --name $(PG_CONTAINER) --memory 512m \
		--publish 127.0.0.1:$(PG_PORT):5432 --tmpfs /var/lib/postgresql/data:size=300m \
		--env POSTGRES_USER=market --env POSTGRES_PASSWORD=throwaway --env POSTGRES_DB=market \
		postgres:17-alpine -c fsync=off -c max_connections=200
	timeout 30 sh -c 'until docker exec $(PG_CONTAINER) pg_isready -q -h 127.0.0.1 -U market; do sleep 0.3; done'

db-down:
	docker stop $(PG_CONTAINER)

run: ## Needs a .env file, see .env.example
	set -a && . ./.env && set +a && go run ./cmd/market
