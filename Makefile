.PHONY: all build build-go gui mcpb vet test conformance cover-core trace golden-update eval eval-fake docker-build docker-up docker-down tidy clean

BIN_DIR ?= bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

all: build test trace

# Builds the console first: every mcp-dsagent binary serves it under /ui/. Requires pnpm.
build: gui build-go

# Go only: reuses the last console build in internal/webui/dist (none: the binary runs without /ui/).
build-go:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN_DIR)/mcp-dsagent ./cmd/mcp-dsagent
	CGO_ENABLED=0 go build -trimpath -o $(BIN_DIR)/fake-dsagent ./deploy/fake-dsagent

gui:
	cd gui && pnpm install --frozen-lockfile && pnpm build:embed
	@touch internal/webui/dist/.gitkeep

# Claude Desktop extension (bin/mcp-dsagent.mcpb); MCPB_VERSION must be semver.
MCPB_VERSION ?= 0.1.0
mcpb: gui
	VERSION=$(MCPB_VERSION) bash deploy/mcpb/build.sh

vet:
	go vet ./...

test:
	go test -race ./...

conformance:
	go test -v ./conformance/ -run '^TestT_'

cover-core:
	@mkdir -p var
	go test -coverpkg=./internal/core/ -coverprofile=var/core.out ./internal/core/ ./conformance/ > /dev/null
	@go tool cover -func=var/core.out | awk '/^total:/ {sub("%","",$$3); print "core coverage: " $$3 "%"; exit ($$3 >= 80) ? 0 : 1}'

trace:
	go run ./conformance/trace

golden-update:
	go test ./internal/mcpserver/ -run GoldenToolSchemas -update

eval: build
	./$(BIN_DIR)/mcp-dsagent eval -c config.yaml --provider provider-a

docker-build:
	docker build -t mcp-dsagent:dev --target server .

docker-up:
	docker compose -f deploy/docker/docker-compose.yaml up -d --build

docker-down:
	docker compose -f deploy/docker/docker-compose.yaml down

tidy:
	go mod tidy

clean:
	rm -rf $(BIN_DIR) var/*.out
