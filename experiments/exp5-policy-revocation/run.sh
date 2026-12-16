#!/usr/bin/env bash
# Experiment 5: Governance Synchronization & Runtime Revocation Edge Cases (R1 #6)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RESULTS_DIR="$SCRIPT_DIR/results"
mkdir -p "$RESULTS_DIR"

CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:21100}"
PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:21200}"
MCP_ADDR="${MCP_ADDR:-127.0.0.1:28590}"
MCP_TOKEN="exp5-bench-token"
FAKE_ADDR="127.0.0.1:21599"

cd "$REPO_ROOT"
[[ -x bin/mcp-dsagent && -x bin/fake-dsagent ]] || task build:go

TMP_DB="$RESULTS_DIR/exp5-audit.db"
rm -f "$TMP_DB"*

PIDS=()
cleanup() {
  for p in "${PIDS[@]:-}"; do
    kill "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
  done
  rm -f "$TMP_DB"* "$RESULTS_DIR"/tmp-exp5c.db*
}
trap cleanup EXIT

./bin/mcp-dsagent eval autopilot --provider-url "$PROVIDER_URL" > "$RESULTS_DIR/autopilot.log" 2>&1 &
PIDS+=($!)

./bin/fake-dsagent -listen "$FAKE_ADDR" -token "valid-secret-token" > "$RESULTS_DIR/fake-5c.log" 2>&1 &
PIDS+=($!)

MCPDS_SERVER_TRANSPORT=http \
MCPDS_SERVER_HTTP_ADDR="$MCP_ADDR" \
MCPDS_SERVER_HTTP_AUTH_MODE=bearer \
MCPDS_SERVER_HTTP_AUTH_TOKENS="$MCP_TOKEN" \
MCPDS_CONNECTOR_BASE_URL="$CONSUMER_URL" \
MCPDS_CONNECTOR_AUTH_MODE=none \
MCPDS_CONNECTOR_PEERS="[{\"alias\":\"weather-provider\",\"url\":\"${PROVIDER_URL}\",\"description\":\"Experiment provider\"}]" \
MCPDS_CATALOG_CACHE_TTL=0s \
MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS=500 \
MCPDS_TOOLS_RATE_LIMIT_BURST=500 \
MCPDS_STORE_DSN="file:${TMP_DB}?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" \
MCPDS_ADMIN_ENABLED=true \
MCPDS_ADMIN_TOKEN="$MCP_TOKEN" \
MCPDS_TELEMETRY_LOG_LEVEL=warn \
  ./bin/mcp-dsagent serve > "$RESULTS_DIR/server.log" 2>&1 &
PIDS+=($!)

for url in "http://${MCP_ADDR}/healthz" "http://${FAKE_ADDR}/health"; do
  for _ in $(seq 1 30); do
    curl -sf "$url" >/dev/null 2>&1 && break
    sleep 0.2
  done
done

go run ./experiments/exp5-policy-revocation \
  -endpoint "http://${MCP_ADDR}/mcp" \
  -token "$MCP_TOKEN" \
  -consumer "$CONSUMER_URL" \
  -provider-url "$PROVIDER_URL" \
  -provider weather-provider \
  -dataset urn:dataset:madrid-daily-weather \
  -mcp-bin ./bin/mcp-dsagent \
  -fake-url "http://${FAKE_ADDR}" \
  -out "$RESULTS_DIR"
