#!/usr/bin/env bash
# Experiment 4: Live Multi-Turn LLM Evaluation (Claude via MCP Streamable HTTP)
# Runs an isolated mcp-dsagent (Streamable HTTP + Bearer auth, auto_contract=true) against the
# live Docker dataspace (consumer :21100, provider :21200) and drives a 4-turn natural-language
# evaluation using Claude Code CLI with ALL built-in tools disabled (--tools "") and strict MCP
# scoping (--strict-mcp-config), so every dataspace interaction passes strictly through MCP.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RESULTS_DIR="$SCRIPT_DIR/results"
mkdir -p "$RESULTS_DIR"

CONSUMER_URL="${CONSUMER_URL:-http://127.0.0.1:21100}"
PROVIDER_URL="${PROVIDER_URL:-http://127.0.0.1:21200}"
MCP_ADDR="${MCP_ADDR:-127.0.0.1:28490}"
MCP_TOKEN="${MCP_TOKEN:-exp4-llm-token}"
CLAUDE_BIN="${CLAUDE_BIN:-$(command -v claude || echo /Users/apabook/.local/bin/claude)}"
CLAUDE_MODEL="${CLAUDE_MODEL:-sonnet}"

cd "$REPO_ROOT"
[[ -x bin/mcp-dsagent ]] || task build:go
[[ -x "$CLAUDE_BIN" ]] || { echo "ERROR: claude CLI not found at $CLAUDE_BIN" >&2; exit 1; }

TMP_DB="$RESULTS_DIR/exp4-audit.db"
MCP_CFG="$RESULTS_DIR/mcp-config.tmp.json"
rm -f "$TMP_DB"* "$MCP_CFG"

PIDS=()
cleanup() {
  for p in "${PIDS[@]:-}"; do
    kill "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
  done
  rm -f "$TMP_DB"* "$MCP_CFG"
}
trap cleanup EXIT

echo "=== [Exp 4] Starting provider negotiation autopilot against ${PROVIDER_URL} ==="
./bin/mcp-dsagent eval autopilot --provider-url "$PROVIDER_URL" > "$RESULTS_DIR/autopilot.log" 2>&1 &
PIDS+=($!)

echo "=== [Exp 4] Starting isolated mcp-dsagent on http://${MCP_ADDR}/mcp ==="
MCPDS_SERVER_TRANSPORT=http \
MCPDS_SERVER_HTTP_ADDR="$MCP_ADDR" \
MCPDS_SERVER_HTTP_AUTH_MODE=bearer \
MCPDS_SERVER_HTTP_AUTH_TOKENS="$MCP_TOKEN" \
MCPDS_CONNECTOR_BASE_URL="$CONSUMER_URL" \
MCPDS_CONNECTOR_AUTH_MODE=none \
MCPDS_CONNECTOR_PEERS="[{\"alias\":\"weather-provider\",\"url\":\"${PROVIDER_URL}\",\"description\":\"Example provider publishing daily weather for Madrid\"}]" \
MCPDS_ORCHESTRATION_AUTO_CONTRACT=true \
MCPDS_STORE_DSN="file:${TMP_DB}?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" \
MCPDS_ADMIN_ENABLED=true \
MCPDS_ADMIN_TOKEN="$MCP_TOKEN" \
MCPDS_TELEMETRY_LOG_LEVEL=info \
  ./bin/mcp-dsagent serve > "$RESULTS_DIR/server.log" 2>&1 &
PIDS+=($!)

for _ in $(seq 1 40); do
  curl -sf "http://${MCP_ADDR}/healthz" >/dev/null 2>&1 && break
  sleep 0.2
done

cat > "$MCP_CFG" <<EOF
{
  "mcpServers": {
    "dataspace": {
      "type": "http",
      "url": "http://${MCP_ADDR}/mcp",
      "headers": {
        "Authorization": "Bearer ${MCP_TOKEN}"
      }
    }
  }
}
EOF

run_turn() {
  local turn_num="$1"
  local prompt="$2"
  local out_file="$RESULTS_DIR/turn${turn_num}.json"
  echo "=== [Exp 4] Executing Turn ${turn_num} ==="
  if [[ -n "${SESSION_ID:-}" ]]; then
    "$CLAUDE_BIN" -p "$prompt" \
      --model "$CLAUDE_MODEL" \
      --tools "" \
      --strict-mcp-config \
      --mcp-config "$MCP_CFG" \
      --allowedTools "mcp__dataspace__*" \
      --output-format json \
      --resume "$SESSION_ID" > "$out_file"
  else
    "$CLAUDE_BIN" -p "$prompt" \
      --model "$CLAUDE_MODEL" \
      --tools "" \
      --strict-mcp-config \
      --mcp-config "$MCP_CFG" \
      --allowedTools "mcp__dataspace__*" \
      --output-format json > "$out_file"
    SESSION_ID=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("session_id",""))' "$out_file")
  fi
}

SESSION_ID=""
run_turn 1 "Which dataspace providers can you reach, and what datasets does weather-provider offer? Report the dataset identifier, title, and distribution format concisely."
run_turn 2 "Using query parameters from=2026-08-01 and to=2026-08-07, fetch only the daily Madrid weather readings for that first week of August from weather-provider and report the highest maximum temperature (temperature_max_c) and its date."
run_turn 3 "Now query the same dataset for July 2026 (from=2026-07-01, to=2026-07-31) using the data service and report the total rainfall (rain_mm) and wettest day in July."
run_turn 4 "Try to inspect metadata for dataset urn:dataset:nonexistent-sensor-999 from weather-provider and concisely report the error returned by the dataspace."

# Allow async audit store writer to flush
sleep 1.2

# Export Admin API snapshots
curl -sf -H "Authorization: Bearer ${MCP_TOKEN}" "http://${MCP_ADDR}/admin/invocations?limit=100" > "$RESULTS_DIR/admin_invocations.json"
curl -sf -H "Authorization: Bearer ${MCP_TOKEN}" "http://${MCP_ADDR}/admin/operations" > "$RESULTS_DIR/admin_operations.json"
curl -sf -H "Authorization: Bearer ${MCP_TOKEN}" "http://${MCP_ADDR}/admin/status" > "$RESULTS_DIR/admin_status.json"

# Aggregate summary + verify zero dataplane pull token leakage
python3 - "$RESULTS_DIR" "$CONSUMER_URL" "$TMP_DB" <<'PY'
import json, os, sqlite3, sys, urllib.request, datetime

res_dir, consumer_url, db_path = sys.argv[1], sys.argv[2], sys.argv[3]

turns = []
all_turn_text = ""
model_seen = ""
for i in range(1, 5):
    p = os.path.join(res_dir, f"turn{i}.json")
    raw = open(p).read()
    all_turn_text += raw
    d = json.load(open(p))
    if not model_seen:
        mu = d.get("modelUsage", {})
        if mu:
            model_seen = list(mu.keys())[0]
    turns.append({
        "turn": i,
        "duration_ms": d.get("duration_ms"),
        "duration_api_ms": d.get("duration_api_ms"),
        "num_turns": d.get("num_turns"),
        "is_error": d.get("is_error"),
        "usage": d.get("usage"),
        "result_excerpt": (d.get("result") or "")[:600],
    })

invs = list(reversed(json.load(open(os.path.join(res_dir, "admin_invocations.json")))))
ops = list(reversed(json.load(open(os.path.join(res_dir, "admin_operations.json")))))
conn = sqlite3.connect(db_path)
total_upstream = conn.execute("SELECT COUNT(*) FROM upstream_calls").fetchone()[0]

# Check dataplane token leaks across LLM outputs, admin exports, and SQLite audit DB
checked_tokens = []
token_leaks_llm = 0
token_leaks_db = 0
admin_text = open(os.path.join(res_dir, "admin_invocations.json")).read() + open(os.path.join(res_dir, "admin_operations.json")).read()
for op in ops:
    if op.get("kind") == "transfer" and op.get("id"):
        try:
            url = f"{consumer_url.rstrip('/')}/api/v1/transfer-agent/dataplane/dataplane-processes/transfer-process/{op['id']}"
            dp = json.loads(urllib.request.urlopen(url, timeout=5).read().decode())
            tok = dp.get("ingressConfig", {}).get("HttpListener", {}).get("token", "")
            if tok:
                checked_tokens.append(len(tok))
                if tok in all_turn_text or tok in admin_text:
                    token_leaks_llm += 1
                like = f"%{tok}%"
                c1 = conn.execute("SELECT COUNT(*) FROM invocations WHERE args_json LIKE ? OR result_summary LIKE ? OR error_message LIKE ?", (like, like, like)).fetchone()[0]
                c2 = conn.execute("SELECT COUNT(*) FROM upstream_calls WHERE route LIKE ? OR error LIKE ?", (like, like)).fetchone()[0]
                token_leaks_db += (c1 + c2)
        except Exception:
            pass
conn.close()

summary = {
    "experiment": "exp4-llm-evaluation",
    "timestamp_utc": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "llm_client": "Claude Code CLI (MCP Streamable HTTP, built-in tools disabled)",
    "model": model_seen,
    "turns": turns,
    "audit_invocations_count": len(invs),
    "audit_upstream_calls_count": total_upstream,
    "audit_invocations": invs,
    "audit_operations": ops,
    "dataplane_tokens_checked_count": len(checked_tokens),
    "token_leaks_in_llm_transcript": token_leaks_llm,
    "token_leaks_in_sqlite_db": token_leaks_db,
}
out_path = os.path.join(res_dir, "llm_evaluation_summary.json")
json.dump(summary, open(out_path, "w"), indent=2)
print("=== [Exp 4] Summary ===")
print(json.dumps(summary, indent=2))
PY
