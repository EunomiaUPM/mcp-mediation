# syntax=docker/dockerfile:1
# Multi-stage build: the React console, then static Go binaries with the console embedded (-tags gui).

ARG NODE_IMAGE=node:22-alpine
ARG GO_IMAGE=golang:1.27-alpine
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian12:nonroot

# Stage 1: build the console into internal/webui/dist.
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS gui-builder
RUN corepack enable
WORKDIR /src/gui
# @eunomia/ui comes vendored (gui/vendor) until its ymir release tarball is published.
COPY gui/package.json gui/pnpm-lock.yaml gui/.npmrc ./
COPY gui/vendor/ ./vendor/
RUN pnpm install --frozen-lockfile
COPY gui/ ./
RUN pnpm build:embed

# Stage 2: cross-compile CGO-free binaries (modernc SQLite needs no CGO).
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY deploy/fake-dsagent/ ./deploy/fake-dsagent/
COPY internal/ ./internal/
COPY --from=gui-builder /src/internal/webui/dist ./internal/webui/dist
RUN mkdir -p /out /out/data && \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -tags gui -ldflags="-s -w -X main.version=${VERSION}" -o /out/mcp-dsagent ./cmd/mcp-dsagent && \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/fake-dsagent ./deploy/fake-dsagent

# Target: mcp-dsagent (MCP over Streamable HTTP on 8090, admin + console on 9464).
FROM ${RUNTIME_IMAGE} AS server
COPY --from=go-builder /out/mcp-dsagent /usr/local/bin/mcp-dsagent
COPY --from=go-builder --chown=65532:65532 /out/data /var/lib/mcp-dsagent
COPY deploy/config.example.yaml /etc/mcp-dsagent/config.yaml
USER 65532:65532
WORKDIR /var/lib/mcp-dsagent
ENV MCPDS_SERVER_TRANSPORT=http \
    MCPDS_SERVER_HTTP_ADDR=0.0.0.0:8090 \
    MCPDS_ADMIN_ADDR=0.0.0.0:9464 \
    MCPDS_STORE_DSN="file:/var/lib/mcp-dsagent/mcp-dsagent.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
EXPOSE 8090 9464
ENTRYPOINT ["/usr/local/bin/mcp-dsagent"]
CMD ["serve", "-c", "/etc/mcp-dsagent/config.yaml"]

# Target: fake-dsagent (simulated consumer ds-agent with a mock data service).
FROM ${RUNTIME_IMAGE} AS fake-dsagent
COPY --from=go-builder /out/fake-dsagent /usr/local/bin/fake-dsagent
USER 65532:65532
EXPOSE 1199
ENTRYPOINT ["/usr/local/bin/fake-dsagent"]
CMD ["-listen", "0.0.0.0:1199"]
