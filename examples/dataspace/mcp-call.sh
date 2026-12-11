#!/usr/bin/env bash
# Calls one mcp-dsagent tool over Streamable HTTP and prints its result as JSON.
#   ./mcp-call.sh list_datasets '{"provider":"weather-provider"}'
#   ./mcp-call.sh --list            (lists the tools)
# Env: MCP_URL (default http://127.0.0.1:$MCP_PORT/mcp, port 8090), MCPDS_TOKEN (default the compose example token).
set -euo pipefail

MCP_URL="${MCP_URL:-http://127.0.0.1:${MCP_PORT:-8090}/mcp}"
TOKEN="${MCPDS_TOKEN:-dataspace-example-token}"
HDR=(-H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')

# rpc BODY [SESSION]: posts one JSON-RPC message; prints the JSON payload (plain JSON or the last SSE data line).
rpc() {
    local body="$1" session="${2:-}" args=("${HDR[@]}")
    [[ -n "$session" ]] && args+=(-H "Mcp-Session-Id: $session")
    curl -sS --max-time 200 "${args[@]}" -d "$body" "$MCP_URL" | sed -n 's/^data: //p; /^{/p' | tail -n1
}

init=$(jq -nc '{jsonrpc:"2.0",id:1,method:"initialize",params:{protocolVersion:"2025-06-18",capabilities:{},
    clientInfo:{name:"mcp-call.sh",version:"1"}}}')
session=$(curl -sS -D - -o /dev/null "${HDR[@]}" -d "$init" "$MCP_URL" | tr -d '\r' \
    | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}')
[[ -n "$session" ]] || { echo "no MCP session (is mcp-dsagent up and the token right?)" >&2; exit 1; }
rpc '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$session" >/dev/null || true

if [[ "${1:-}" == "--list" ]]; then
    rpc '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' "$session" | jq -r '.result.tools[] | "\(.name)\t\(.description | split("\n")[0])"'
    exit 0
fi

tool="${1:?usage: mcp-call.sh <tool> [json-args] | --list}"
args="${2:-{\}}"
out=$(rpc "$(jq -nc --arg t "$tool" --argjson a "$args" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:$t,arguments:$a}}')" "$session")
# Prefer structuredContent; fall back to the text content.
printf '%s' "$out" | jq 'if .error then .error
    elif .result.structuredContent then (.result.structuredContent + {isError: (.result.isError // false)})
    else (.result.content | map(.text // empty) | join("\n") | (fromjson? // .)) end'
