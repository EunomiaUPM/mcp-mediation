#!/usr/bin/env bash
# Experiment 2: N=100 Reliability, Response Consistency, Audit Determinism & Token Confinement
# Runs an isolated mcp-dsagent (Streamable HTTP + Bearer auth, catalog cache disabled for uncached
# end-to-end verification) against the live Docker dataspace (consumer :21100, provider :21200).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RESULTS_DIR="$SCRIPT_DIR/results"
mkdir -p "$RESULTS_DIR"

CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:21100}"
PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:21200}"
MCP_ADDR="${MCP_ADDR:-127.0.0.1:28190}"
MCP_TOKEN="${MCP_TOKEN:-exp2-bench-token}"
N_REQUESTS="${N_REQUESTS:-100}"
N_CYCLES="${N_CYCLES:-10}"

TMP_DB="$RESULTS_DIR/exp2-audit.db"
rm -f "$TMP_DB" "$TMP_DB-shm" "$TMP_DB-wal"

cd "$REPO_ROOT"
[[ -x bin/mcp-dsagent ]] || task build:go

echo "=== [Exp 2] Starting provider negotiation autopilot against ${PROVIDER_URL} ==="
./bin/mcp-dsagent eval autopilot --provider-url "$PROVIDER_URL" > "$RESULTS_DIR/autopilot.log" 2>&1 &
AUTOPILOT_PID=$!

echo "=== [Exp 2] Starting isolated mcp-dsagent on http://${MCP_ADDR}/mcp ==="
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
SERVER_PID=$!
trap 'kill "$SERVER_PID" "$AUTOPILOT_PID" 2>/dev/null || true; wait "$SERVER_PID" "$AUTOPILOT_PID" 2>/dev/null || true; rm -f "$TMP_DB" "$TMP_DB-shm" "$TMP_DB-wal"' EXIT

for _ in $(seq 1 30); do
  if curl -sf "http://${MCP_ADDR}/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done

go run ./experiments/exp2-reliability-consistency \
  -endpoint "http://${MCP_ADDR}/mcp" \
  -token "$MCP_TOKEN" \
  -consumer "$CONSUMER_URL" \
  -provider weather-provider \
  -dataset urn:dataset:madrid-daily-weather \
  -n "$N_REQUESTS" \
  -cycles "$N_CYCLES" \
  -db "$TMP_DB" \
  -out "$RESULTS_DIR"
