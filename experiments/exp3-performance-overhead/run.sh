#!/usr/bin/env bash
# Experiment 3: Performance Overhead Benchmark (With vs. Without Mediation Layer)
# Runs paired N=100 (+10 warmup) benchmarks across two complementary testbeds:
#   (A) real-dataspace: live Docker dataspace (Heimdall + consumer :21100 + provider :21200 + weather service)
#   (B) fake-dsagent:   loopback fake connector (:21199) isolating pure sub-millisecond mediator overhead.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RESULTS_DIR="$SCRIPT_DIR/results"
mkdir -p "$RESULTS_DIR"

CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:21100}"
PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:21200}"
N_REQUESTS="${N_REQUESTS:-100}"
WARMUP="${WARMUP:-10}"
MCP_TOKEN="exp3-bench-token"

cd "$REPO_ROOT"
[[ -x bin/mcp-dsagent && -x bin/fake-dsagent ]] || task build:go

PIDS=()
cleanup() {
  for p in "${PIDS[@]:-}"; do
    kill "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
  done
  rm -f "$RESULTS_DIR"/tmp-*.db* "$RESULTS_DIR"/exp3-http-*.db*
}
trap cleanup EXIT

wait_http() {
  local url="$1"
  for _ in $(seq 1 40); do
    if curl -sf "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.2
  done
  echo "ERROR: $url did not become ready" >&2
  return 1
}

# --- Part A: Real Full Dataspace Stack ---
echo "=== [Exp 3A] Real Dataspace Stack (${CONSUMER_URL} <-> ${PROVIDER_URL}) ==="
./bin/mcp-dsagent eval autopilot --provider-url "$PROVIDER_URL" > "$RESULTS_DIR/autopilot.log" 2>&1 &
PIDS+=($!)

DB_REAL="$RESULTS_DIR/exp3-http-real.db"
rm -f "$DB_REAL"*
MCPDS_SERVER_TRANSPORT=http \
MCPDS_SERVER_HTTP_ADDR="127.0.0.1:28290" \
MCPDS_SERVER_HTTP_AUTH_MODE=bearer \
MCPDS_SERVER_HTTP_AUTH_TOKENS="$MCP_TOKEN" \
MCPDS_CONNECTOR_BASE_URL="$CONSUMER_URL" \
MCPDS_CONNECTOR_AUTH_MODE=none \
MCPDS_CONNECTOR_PEERS="[{\"alias\":\"weather-provider\",\"url\":\"${PROVIDER_URL}\",\"description\":\"Experiment provider\"}]" \
MCPDS_CATALOG_CACHE_TTL=0s \
MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS=1000 \
MCPDS_TOOLS_RATE_LIMIT_BURST=1000 \
MCPDS_STORE_DSN="file:${DB_REAL}?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" \
MCPDS_ADMIN_ENABLED=true \
MCPDS_ADMIN_TOKEN="$MCP_TOKEN" \
MCPDS_TELEMETRY_LOG_LEVEL=error \
  ./bin/mcp-dsagent serve > "$RESULTS_DIR/server-real.log" 2>&1 &
PIDS+=($!)
wait_http "http://127.0.0.1:28290/healthz"

go run ./experiments/exp3-performance-overhead \
  -env real-dataspace \
  -consumer "$CONSUMER_URL" \
  -provider-url "$PROVIDER_URL" \
  -provider weather-provider \
  -dataset urn:dataset:madrid-daily-weather \
  -mcp-bin ./bin/mcp-dsagent \
  -http-endpoint http://127.0.0.1:28290/mcp \
  -http-token "$MCP_TOKEN" \
  -http-db "$DB_REAL" \
  -warmup "$WARMUP" \
  -n "$N_REQUESTS" \
  -stateful=true \
  -out-json "$RESULTS_DIR/overhead_real.json" \
  -out-csv "$RESULTS_DIR/overhead_real_raw.csv"

# --- Part B: Local Fake Connector (Isolating Pure Mediator Overhead) ---
echo "=== [Exp 3B] Local Loopback fake-dsagent (127.0.0.1:21199) ==="
./bin/fake-dsagent -listen 127.0.0.1:21199 -agree-after 1 > "$RESULTS_DIR/fake-dsagent.log" 2>&1 &
PIDS+=($!)
wait_http "http://127.0.0.1:21199/health"

DB_FAKE="$RESULTS_DIR/exp3-http-fake.db"
rm -f "$DB_FAKE"*
MCPDS_SERVER_TRANSPORT=http \
MCPDS_SERVER_HTTP_ADDR="127.0.0.1:28291" \
MCPDS_SERVER_HTTP_AUTH_MODE=bearer \
MCPDS_SERVER_HTTP_AUTH_TOKENS="$MCP_TOKEN" \
MCPDS_CONNECTOR_BASE_URL="http://127.0.0.1:21199" \
MCPDS_CONNECTOR_AUTH_MODE=none \
MCPDS_CONNECTOR_PEERS='[{"alias":"fake-provider","did":"did:web:provider.fake","url":"http://127.0.0.1:21199"}]' \
MCPDS_CATALOG_CACHE_TTL=0s \
MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS=1000 \
MCPDS_TOOLS_RATE_LIMIT_BURST=1000 \
MCPDS_STORE_DSN="file:${DB_FAKE}?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" \
MCPDS_ADMIN_ENABLED=true \
MCPDS_ADMIN_TOKEN="$MCP_TOKEN" \
MCPDS_TELEMETRY_LOG_LEVEL=error \
  ./bin/mcp-dsagent serve > "$RESULTS_DIR/server-fake.log" 2>&1 &
PIDS+=($!)
wait_http "http://127.0.0.1:28291/healthz"

go run ./experiments/exp3-performance-overhead \
  -env fake-dsagent \
  -consumer http://127.0.0.1:21199 \
  -provider-url http://127.0.0.1:21199 \
  -provider fake-provider \
  -provider-did did:web:provider.fake \
  -dataset urn:dataset:traffic \
  -mcp-bin ./bin/mcp-dsagent \
  -http-endpoint http://127.0.0.1:28291/mcp \
  -http-token "$MCP_TOKEN" \
  -http-db "$DB_FAKE" \
  -warmup "$WARMUP" \
  -n "$N_REQUESTS" \
  -stateful=false \
  -out-json "$RESULTS_DIR/overhead_fake.json" \
  -out-csv "$RESULTS_DIR/overhead_fake_raw.csv"

# Combine both JSON reports into a single summary
python3 - "$RESULTS_DIR/overhead_real.json" "$RESULTS_DIR/overhead_fake.json" "$RESULTS_DIR/overhead_summary.json" <<'PY'
import json, sys, datetime
real = json.load(open(sys.argv[1]))
fake = json.load(open(sys.argv[2]))
out = {
    "experiment": "exp3-performance-overhead",
    "timestamp_utc": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "environments": [real, fake],
}
json.dump(out, open(sys.argv[3], "w"), indent=2)
print("=== [Exp 3] Combined summary written to", sys.argv[3], "===")
PY
