.PHONY: help db db-stop run dev build migrate seed test test-integration parity cover coverage-floor requirements api api-breaking test-e2e vet lint sqlc docker-build clean \
	sandbox sandbox-keys run-sandbox \
	staging-up staging-down staging-ca staging-logs load-seed test-load \
	clients-up clients-down clients-logs

DB_PORT ?= 5434
DATABASE_URL ?= postgres://logistics:logistics@localhost:$(DB_PORT)/logistics?sslmode=disable
# Integration tests create (and drop) a scratch database on this server.
TEST_DATABASE_URL ?= postgres://logistics:logistics@localhost:$(DB_PORT)/postgres?sslmode=disable
export DATABASE_URL
# make db starts RabbitMQ and Redis too; RABBITMQ_URL= or REDIS_URL= runs
# without one.
RABBITMQ_PORT ?= 5673
RABBITMQ_URL ?= amqp://kiflet:kiflet@localhost:$(RABBITMQ_PORT)/
export RABBITMQ_URL
REDIS_PORT ?= 6380
REDIS_URL ?= redis://localhost:$(REDIS_PORT)/0
export REDIS_URL
# Runs a command with .env's settings, when there is one: the app, its demo
# data and the sandbox, but not the tests or staging, which have their own.
# .env wins over the three defaults above, and what is given with the command
# (PORT=8090 make run) wins over .env.
WITH_ENV = scripts/with-env.sh
export DEFAULTED = $(foreach v,DATABASE_URL RABBITMQ_URL REDIS_URL,$(if $(filter file,$(origin $v)),$v))
# Development: the database, and the sandbox in a container if wanted.
DEV = docker compose -f deployments/dev/compose.yml
# Runs a command with sandbox.env's settings, for the app and the sandbox.
WITH_SANDBOX_ENV = set -a && . deployments/dev/sandbox.env && set +a &&
# Staging: production's compose file, with the provider sandbox for the
# providers (deployments/staging/compose.yml).
STAGING = docker compose -f deployments/docker-compose.prod.yml -f deployments/staging/compose.yml \
	--env-file deployments/staging/staging.env
STAGING_CA = tmp/staging-ca.crt
# The backend as Kiflet/web and Kiflet/mobile use it while they are built
# (deployments/clients/compose.yml), from images built from this working
# tree: no registry needed.
CLIENTS = KIFLET_BACKEND_IMAGE=kiflet KIFLET_SANDBOX_IMAGE=kiflet-sandbox KIFLET_TAG=latest \
	docker compose -f deployments/clients/compose.yml
# The linters `make lint` runs. Dependabot doesn't see these.
GOLANGCI_LINT_VERSION = v2.15.0
GITLEAKS_VERSION = v8.30.1
REDOCLY_VERSION = 2.76.0
# The generators make api runs.
OAPI_CODEGEN_VERSION = v2.8.2
OASDIFF_VERSION = v1.35.0

help:
	@echo "Kiflet"
	@echo "  make db                 start the development database (port $(DB_PORT)), RabbitMQ ($(RABBITMQ_PORT)) and Redis ($(REDIS_PORT))"
	@echo "  make seed               migrate and load the demo company"
	@echo "  make run                run the app on :8080, templates reloaded from disk"
	@echo "  make dev                run with rebuild on Go changes (air)"
	@echo "  make sandbox            run the provider sandbox on :8091: SMS, telebirr, CBE Birr"
	@echo "  make run-sandbox        run the app with its providers pointed at the sandbox"
	@echo "  make test               unit tests"
	@echo "  make test-integration   end-to-end tests against the database"
	@echo "  make parity             the app beside itself as an earlier commit had it: every answer and row compared"
	@echo "  make cover              both, with what they cover of each package, checked against its floor"
	@echo "  make coverage-floor     raise each package's floor to what make cover measured"
	@echo "  make requirements       write docs/requirements.md, which tests cover each requirement"
	@echo "  make api                generate the Go and TypeScript code of api/openapi/v1.yaml"
	@echo "  make api-breaking       compare api/openapi/v1.yaml with BASE (origin/main) for breaking changes"
	@echo "  make staging-up         run staging at https://kiflet.localhost:8443"
	@echo "  make test-e2e           end-to-end tests against staging"
	@echo "  make load-seed          add LOAD_PHONES drivers on the road to staging, for the load test"
	@echo "  make test-load          the load test against staging (k6), then how long positions waited"
	@echo "  make staging-down       remove staging and its data"
	@echo "  make clients-up         build and run the backend for Kiflet/web and Kiflet/mobile: the app on :8080"
	@echo "                         with the demo company, the provider sandbox on :8091 (clients-down, clients-logs)"
	@echo "  make build              build bin/kiflet and bin/kiflet-sandbox"
	@echo "  make migrate            apply migrations"
	@echo "  make vet                go vet, the tests included"
	@echo "  make lint               golangci-lint, the JavaScript parsed, and a secret scan of the history"
	@echo "  make sqlc               regenerate the modules' stores from their queries"
	@echo "  make docker-build       build the production image and the sandbox's"

db:
	DB_PORT=$(DB_PORT) RABBITMQ_PORT=$(RABBITMQ_PORT) REDIS_PORT=$(REDIS_PORT) $(DEV) up -d --wait postgres rabbitmq redis

db-stop:
	$(DEV) down

run:
	DEV_RELOAD=true $(WITH_ENV) go run ./cmd/server serve

dev:
	@command -v air >/dev/null || go install github.com/air-verse/air@v1.62.0
	DEV_RELOAD=true $(WITH_ENV) air -c .air.toml

# The provider sandbox and the app pointed at it, in two terminals with the
# same PORT. The telebirr keys are made on the first run. sandbox.env's
# settings win over .env's.
sandbox: sandbox-keys
	$(WITH_SANDBOX_ENV) $(WITH_ENV) go run ./cmd/sandbox

run-sandbox: sandbox-keys
	$(WITH_SANDBOX_ENV) DEV_RELOAD=true $(WITH_ENV) go run ./cmd/server serve

sandbox-keys:
	@go run ./cmd/sandbox keys

build:
	CGO_ENABLED=0 go build -trimpath -o bin/kiflet ./cmd/server
	CGO_ENABLED=0 go build -trimpath -o bin/kiflet-sandbox ./cmd/sandbox

migrate:
	$(WITH_ENV) go run ./cmd/server migrate

seed:
	$(WITH_ENV) go run ./cmd/server seed

test:
	go test ./...

test-integration:
	TEST_DATABASE_URL=$(TEST_DATABASE_URL) go test -tags integration -count=1 ./tests/integration/

# The app beside itself as it was before its rewrite of December 2026, on
# two copies of the same data: the same requests to both, and every answer
# and stored row compared. PARITY_BASE names another commit to compare with.
parity:
	TEST_DATABASE_URL=$(TEST_DATABASE_URL) go test -tags parity -count=1 -v ./tests/parity/

# The unit and integration tests together, measuring what they cover of
# every package: coverage.out, a table by package, and a check against
# each package's floor (tests/coverage-floor.txt), which fails below it.
# CI runs this.
cover:
	go test -count=1 -coverpkg=./... -coverprofile=coverage-unit.out ./...
	TEST_DATABASE_URL=$(TEST_DATABASE_URL) go test -tags integration -count=1 \
		-coverpkg=./... -coverprofile=coverage-integration.out ./tests/integration/
	@scripts/coverage-merge.sh coverage-unit.out coverage-integration.out > coverage.out
	@scripts/coverage-summary.sh coverage.out
	@scripts/coverage-floor.sh check coverage.out

# Raises each package's floor to what coverage.out measured; it never
# lowers one. Raise it from CI's profile, whose Go release the floor is
# for: gh run download <run> -n coverage. Commit tests/coverage-floor.txt
# with the tests that raised it.
coverage-floor:
	scripts/coverage-floor.sh raise coverage.out

# docs/requirements.md: which tests name each requirement in their doc
# comments, and which requirements none does. go test ./tests/ checks it.
requirements:
	go test ./tests/ -run TestRequirements -count=1 -update

# Against staging (make staging-up), through Caddy as a browser and the
# providers reach it. Restoring two backups takes most of the time.
test-e2e:
	E2E_CA_FILE=$(CURDIR)/$(STAGING_CA) go test -tags e2e -count=1 -timeout 25m -v ./tests/e2e/

staging-up:
	$(STAGING) up -d --build --wait --wait-timeout 600
	@$(MAKE) --no-print-directory staging-ca
	@echo "Staging is up: https://kiflet.localhost:8443, the sandbox at https://sandbox.kiflet.localhost:8443"
	@echo "and email at https://mail.kiflet.localhost:8443. Caddy's root certificate is $(STAGING_CA)."

staging-down:
	$(STAGING) down --volumes --remove-orphans

# The load test (tests/load, docs/deploy.md "Load test"), on a staging
# started with make staging-up: LOAD_PHONES drivers, 200 to a company.
LOAD = $(STAGING) -f tests/load/compose.yml
LOAD_PHONES ?= 12000
LOAD_DURATION ?= 15m
K6_IMAGE = grafana/k6:2.3.0

load-seed:
	$(LOAD) up -d --wait app
	@mkdir -p tmp
	$(LOAD) exec -T app kiflet seed-load --on=kiflet.localhost \
		--companies=$$(( ($(LOAD_PHONES) + 199) / 200 )) \
		--drivers=$$(( $(LOAD_PHONES) < 200 ? $(LOAD_PHONES) : 200 )) > tmp/load-phones.json

test-load:
	docker run --rm --network host --add-host kiflet.localhost:127.0.0.1 \
		-v $(CURDIR)/tests/load:/load:ro -v $(CURDIR)/tmp:/data:ro \
		-e PHONES=/data/load-phones.json -e BASE_URL=https://kiflet.localhost:8443 -e INSECURE=1 \
		-e DURATION=$(LOAD_DURATION) $(K6_IMAGE) run /load/sync.js; \
	status=$$?; $(LOAD) exec -T postgres psql -U logistics -d logistics < tests/load/report.sql; exit $$status

# Caddy's root certificate, for the tests, curl or a browser to trust.
staging-ca:
	@mkdir -p $(dir $(STAGING_CA))
	@$(STAGING) cp caddy:/data/caddy/pki/authorities/local/root.crt $(STAGING_CA)

staging-logs:
	$(STAGING) logs --follow --tail=100

# Rebuilt from this working tree on every run, with a fresh demo company:
# the database is in memory.
clients-up: docker-build
	$(CLIENTS) up -d --wait --wait-timeout 300
	@echo "The backend is up: http://localhost:$${KIFLET_PORT:-8080} (demo logins in README),"
	@echo "the provider sandbox, with the texts the phones get, at http://localhost:$${SANDBOX_PORT:-8091},"
	@echo "and the email it sends at http://localhost:$${MAIL_PORT:-8025}."

clients-down:
	$(CLIENTS) down --volumes

clients-logs:
	$(CLIENTS) logs --follow --tail=100

vet:
	go vet ./...
	go vet -tags integration ./tests/...
	go vet -tags e2e ./tests/...

# golangci-lint over the Go (.golangci.yml); Node parsing each script of our
# own, which browsers run as written, with no build step to catch a slip (the
# driver app's as the ES modules they are, whatever Node's version); and
# gitleaks over the whole history (.gitleaks.toml).
lint:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run
	@for f in $$(git ls-files '*.js' ':!:*/vendor/*'); do \
		case $$f in \
		internal/http/server/static/driver/sw.js) node --check "$$f" ;; \
		internal/http/server/static/driver/*|tests/load/*) node --input-type=module --check <"$$f" || { echo "in $$f"; false; } ;; \
		*) node --check "$$f" ;; \
		esac || exit 1; \
	done
	go run github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION) git --redact --no-banner .
	npx --yes @redocly/cli@$(REDOCLY_VERSION) lint --format=stylish api/openapi/v1.yaml

sqlc:
	sqlc generate -f sqlc/sqlc.yaml

# What is generated from the API's specification: the Go types and server
# interface (internal/platform/api) and @kiflet/api's TypeScript types
# (api/typescript). CI runs it and fails on a difference.
api:
	go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) \
		-config internal/platform/api/oapi-codegen.yaml api/openapi/v1.yaml
	cd api/typescript && npm ci --silent && npm run --silent generate
	go run ./internal/tools/apisurface -document public api/openapi/v1.yaml > internal/http/server/static/openapi.json

# Breaking changes to the API's specification since BASE (CI: the pull
# request's base): scripts/api-breaking.sh.
BASE ?= origin/main
api-breaking:
	OASDIFF_VERSION=$(OASDIFF_VERSION) scripts/api-breaking.sh $(BASE)

docker-build:
	docker build -t kiflet:latest .
	docker build --target sandbox -t kiflet-sandbox:latest .

clean:
	rm -rf bin tmp
