.PHONY: setup lint lint-go lint-web generate format vuln test test-go test-web test-pg test-service test-upgrade test-faults fuzz fuzz-parsers scan images test-stage3 test-cores test-failures up cutover cutover-recommendations rollback down web e2e e2e-browsers test-load test-alerts measure-plan measure measure-dry comparison db-up db-down broker-up migrate run audit events events-replay run-provider run-payments run-recommendations seed

FAULT_RUNS := 200
# Which stage `make up` starts. Stages 1 and 2 run the code of their tags, stage 3 the code in this folder.
STAGE := 3
# Stage 3, and with OBSERVE=1 also Jaeger and Prometheus.
COMPOSE := docker compose --file deploy/compose.stage3.yaml $(if $(OBSERVE),--file deploy/compose.observe.yaml)
SHARE := 100
PG_CONTAINER := everything-ms-go-pg
PG_PORT := 18433
PG_IMAGE := postgres:17.12-alpine3.25@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325
NATS_CONTAINER := everything-ms-go-nats
NATS_PORT := 18422
NATS_IMAGE := nats:2.15.4-alpine3.25@sha256:fa092d225d8f01cf6a2e8dd0cb51f2dc9457a4cabc47996c18eb1c0bd79aa523
# Use the installed Go. Without this, a dependency could make Go download another version.
export GOTOOLCHAIN := local
export MARKET_TEST_DATABASE_URL ?= postgres://market:throwaway@127.0.0.1:$(PG_PORT)/market
export MARKET_TEST_NATS_URL ?= nats://127.0.0.1:$(NATS_PORT)
# For the test that kills its own broker. A comment behind the value would leave a space in it.
export MARKET_TEST_NATS_IMAGE ?= $(NATS_IMAGE)

setup: ## Download the modules and packages, build the pinned tools into bin/
	go mod download
	go build -C tools -o ../bin/ tool
	pnpm install --frozen-lockfile

lint: lint-go lint-web ## Formatting, suspicious code, types, imports between modules, stale generated code

lint-go:
	test -z "$$(gofmt -l . | tee /dev/stderr)"
	go mod tidy -diff
	go vet ./...
	bin/staticcheck ./...
	bin/sqlc diff
	go test -count=1 ./internal/arch # which module may import which

lint-web:
	pnpm --filter web --filter e2e lint

generate: ## Go code from the SQL of each module, TypeScript types from the contract
	bin/sqlc generate
	pnpm --filter web types

format:
	gofmt -w .
	pnpm --filter web --filter e2e format

vuln: ## Known vulnerabilities in the code that is used. An old patch version of Go counts too
	bin/govulncheck ./...

test: test-go test-web ## Everything that needs no PostgreSQL

test-go:
	MARKET_TEST_DATABASE_URL= MARKET_TEST_NATS_URL= MARKET_TEST_NATS_IMAGE= go test -race -count=1 ./... # Go does not see what docker and `go list` read, and would keep an old result

test-web:
	pnpm --filter web test

test-pg: ## All tests. Needs `make db-up`, or MARKET_TEST_DATABASE_URL and MARKET_TEST_NATS_URL
	go test -race -count=1 ./...

test-service: ## The tests of the application again, with payments and recommendations in their services
	MARKET_TEST_SERVICES=yes go test -race -count=1 ./internal/app

test-upgrade: ## Stage 1 from its tag becomes this code while it serves. Needs `make db-up` and the tag
	MARKET_UPGRADE=1 go test -race -count=1 ./tests/upgrade

test-faults: ## 200 random runs with faults, and an audit after each. Needs PostgreSQL
	MARKET_FAULT_RUNS=$(FAULT_RUNS) go test -race -count=1 -run TestRandomFaults ./internal/app

fuzz: ## Generated requests against the contract. Needs PostgreSQL and uv
	MARKET_FUZZ=1 go test -race -count=1 -run TestGeneratedRequests ./internal/app

FUZZ_TIME = 30s
fuzz-parsers: ## Random bytes for everything that reads what a stranger sends. FUZZ_TIME is for each of them
	grep -ro --include='*_test.go' 'func Fuzz[A-Za-z]*' internal | sed 's|/[^/]*:func | |' | \
		xargs -P 4 -L 1 sh -c 'go test -run "^$$" -fuzz "^$$1$$" -fuzztime $(FUZZ_TIME) -fuzzminimizetime 100x -parallel 2 ./$$0'

TRIVY = aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36
SEMGREP = semgrep/semgrep:1.189.0@sha256:2408c330d17e5454690bb878ecbe48161ca20dca131c763128f0dc4b01e27d40
HADOLINT = hadolint/hadolint:2.17.0@sha256:fcfb13bca1f605f3eb57d6afe57feb3451d1d4cbdfee1d3bdeeb3e7275b0f569
scan: ## Known holes in packages, mistakes in the containers and risky code. Needs Docker and the internet, and sends no code
	docker run --rm --interactive $(HADOLINT) <deploy/Dockerfile
	docker run --rm --memory 2g --volume "$(CURDIR):/src:ro" $(TRIVY) fs --scanners vuln,misconfig,secret \
		--severity HIGH,CRITICAL --exit-code 1 --skip-dirs .stages --skip-dirs artifacts --skip-dirs '**/node_modules' /src
	docker run --rm --memory 3g --volume "$(CURDIR):/src:ro" $(SEMGREP) semgrep scan --metrics off --quiet \
		--config p/default --config p/typescript /src

web: ## Build the frontend into web/dist, and check the size of its JavaScript
	pnpm --filter web build

e2e: web ## The journeys of a learner and an instructor against a fresh stage 3. Needs Docker only
	pnpm --filter e2e exec playwright install --only-shell chromium
	scripts/stage3.sh scripts/journeys.sh

e2e-browsers: web ## The same journeys in Firefox and WebKit. Takes about five minutes
	pnpm --filter e2e exec playwright install firefox webkit
	scripts/stage3.sh scripts/browsers.sh

images: ## The programs of stage 3 as images, also in bin/images.tar. The targets below take them with STAGE3_PREBUILT=yes
	mkdir -p bin
	env $$(grep -o '[A-Z_]*:?' deploy/compose.stage3.yaml | sort -u | sed 's/:?/=unused/') $(COMPOSE) build --quiet # it wants all secrets and uses none
	docker save --output bin/images.tar $(addprefix everything-ms-,market payments recommendations fakepay)

test-stage3: web ## What only a running stage 3 can show: the gateway, the network, a service that is away
	OBSERVE=1 scripts/stage3.sh go test -race -count=1 -v -skip '$(CORES)|$(FAILURES)' ./tests/stage3

# Two groups of long tests, so that CI can give each a computer. What is in neither runs in test-stage3.
CORES = TestTwoCores|TestNewRoutes
test-cores: web ## A second core starts and dies, and the routes change, while a crowd buys courses
	scripts/stage3.sh go test -race -count=1 -v -run '$(CORES)' ./tests/stage3

FAILURES = TestNoPurchaseIsLost|TestAKilledCutover
test-failures: web ## Servers restart and cut-overs are killed, while a crowd buys courses
	scripts/stage3.sh go test -race -count=1 -v -run '$(FAILURES)' ./tests/stage3

# Pinned in load/measure/shop.go.
K6_IMAGE = $(shell sed -n 's/.*k6 *= "\(.*\)"/\1/p' load/measure/shop.go)
PROTOCOL := load/protocol.json

test-load: ## Reads the k6 scripts without sending anything
	for script in mixed checkout saturation; do \
		docker run --rm --volume $(CURDIR)/load:/load:ro --volume $(CURDIR)/load/measure/testdata/visitors:/run:ro $(K6_IMAGE) \
			inspect --env RATE=40 --env WARMUP=60 --env MEASURE=300 --env STEPS=15 /load/$$script.js >/dev/null || exit 1; done

test-alerts: ## The rules that call somebody, against made-up metrics
	docker run --rm --volume $(CURDIR)/deploy/prometheus:/rules:ro --workdir /rules --entrypoint promtool \
		$$(sed -n 's/.*image: \(prom\/.*\)/\1/p' deploy/compose.observe.yaml) test rules alerts_test.yml

measure-plan: ## What a measurement of all stages runs, and how long it takes. PROTOCOL=load/protocol-night.json is shorter
	go run ./load/measure plan -protocol $(PROTOCOL)

measure: ## Measures all stages, unattended. It goes on where it stopped. See load/README.md first
	go build -o bin/measure ./load/measure
	$(shell command -v systemd-inhibit >/dev/null && echo systemd-inhibit --what=idle:sleep --why=measuring) bin/measure run -protocol $(PROTOCOL)

measure-dry: ## Every test for 20 seconds. Proves that the tools work, and its numbers are no results
	go run ./load/measure run -protocol load/protocol-dry.json -results .stages/dry

comparison: ## docs/COMPARISON.md from the results
	go run ./load/measure report -protocol $(PROTOCOL)

deploy/.env:
	scripts/stage3-env.sh > $@

up: deploy/.env $(if $(filter 3,$(STAGE)),web) ## STAGE=1, 2 or 3 in containers, on http://127.0.0.1:18080. OBSERVE=1 adds Jaeger and Prometheus to stage 3
ifeq ($(STAGE),3)
	docker volume inspect everything-ms_core-db >/dev/null 2>&1 || rm -f deploy/traefik/routes/payments.yaml deploy/traefik/routes/recommendations.yaml # of data that is gone
	STAGE3_USER=$$(id -u):$$(id -g) $(COMPOSE) up --build --detach --wait
else
	STAGE_SOURCE=$$(scripts/source.sh $(STAGE)) docker compose --file deploy/compose.stage$(STAGE).yaml up --build --detach --wait
endif

cutover: ## Moves payments into its service, while the shop goes on. `make rollback` moves it back
	STAGE3_USER=$$(id -u):$$(id -g) $(COMPOSE) run --rm operator cutover payments

cutover-recommendations: ## Sends SHARE % of the requests for recommendations to their service, 0 brings them back
	STAGE3_USER=$$(id -u):$$(id -g) $(COMPOSE) run --rm operator cutover recommendations $(SHARE)

rollback:
	STAGE3_USER=$$(id -u):$$(id -g) $(COMPOSE) run --rm operator cutover payments rollback

down: ## Stops all stages. Their data stays, `docker volume ls --filter name=everything-ms` lists it
	for stage in 1 2 3; do STAGE_SOURCE=. docker compose --file deploy/compose.stage$$stage.yaml down --remove-orphans; done

# The data lives in memory and is gone after `make db-down`. The tests log in thousands of times, and hashing this
# password 4096 times for each login would take a sixth of their time.
db-up: broker-up ## Throwaway PostgreSQL on 127.0.0.1:18433, and the broker
	docker run --detach --rm --name $(PG_CONTAINER) --memory 1536m \
		--publish 127.0.0.1:$(PG_PORT):5432 --tmpfs /var/lib/postgresql/data:size=1200m \
		--env POSTGRES_USER=market --env POSTGRES_PASSWORD=throwaway --env POSTGRES_DB=market \
		--env POSTGRES_INITDB_ARGS='-c scram_iterations=1' \
		$(PG_IMAGE) -c fsync=off -c max_connections=300 -c max_wal_size=128MB
	timeout 30 sh -c 'until docker exec $(PG_CONTAINER) pg_isready -q -h 127.0.0.1 -U market; do sleep 0.3; done'
	docker exec $(PG_CONTAINER) createdb -U market payments
	docker exec $(PG_CONTAINER) createdb -U market recommendations

broker-up: ## Throwaway NATS with JetStream on 127.0.0.1:18422
	docker run --detach --rm --name $(NATS_CONTAINER) --memory 256m --cpus 2 \
		--publish 127.0.0.1:$(NATS_PORT):4222 $(NATS_IMAGE) -js -sd /tmp/data

db-down: ## Removes both, with their data
	docker stop $(PG_CONTAINER) $(NATS_CONTAINER)

migrate: ## Needs a .env file, see .env.example
	set -a && . ./.env && set +a && go run ./cmd/market migrate

run: migrate ## The application. Needs `make web` for the pages
	set -a && . ./.env && set +a && go run ./cmd/market

audit: ## Do the modules agree about every purchase? Fails when they do not
	set -a && . ./.env && set +a && go run ./cmd/market audit

events: ## Events that a listener failed on five times. `make events-replay` sends them again
	set -a && . ./.env && set +a && go run ./cmd/market events

events-replay:
	set -a && . ./.env && set +a && go run ./cmd/market events replay

run-provider: ## The fake payment provider, next to `make run`
	set -a && . ./.env && set +a && go run ./cmd/fakepay

run-payments: ## The payments service, next to `make run`. It waits until payments has moved there
	set -a && . ./.env && set +a && go run ./cmd/payments migrate && go run ./cmd/payments

run-recommendations: ## The recommendations service, next to `make run`. It waits for its copy, see `market cutover`
	set -a && . ./.env && set +a && go run ./cmd/recommendations migrate && go run ./cmd/recommendations

seed: ## Courses, a learner and an instructor for a running application. Prints their passwords
	go run ./cmd/seed
