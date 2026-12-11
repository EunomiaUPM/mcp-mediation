#!/usr/bin/env bash
# Starts the example dataspace in one go: checks the host ports, builds and starts the stack, waits
# for it to be healthy and onboards it. Safe to run again on a running stack.
set -euo pipefail
cd "$(dirname "$0")"

port_holder() { lsof -nP -iTCP:"$1" -sTCP:LISTEN 2>/dev/null | awk 'NR>1 {print $1" (pid "$2")"}' | sort -u | paste -sd, - || true; }

PORTS=("CONSUMER_PORT:${CONSUMER_PORT:-1100}" "PROVIDER_PORT:${PROVIDER_PORT:-1200}"
       "HEIMDALL_PORT:${HEIMDALL_PORT:-1500}" "MCP_PORT:${MCP_PORT:-8090}")

# A port held by anything but this stack would make the scripts talk to the wrong process.
running=$(docker compose ps --status running -q 2>/dev/null | wc -l | tr -d ' ')
if [[ "$running" == 0 ]]; then
    # Only the MCP port moves on its own: clients find it in the summary, while the agents keep the
    # ports the Claude Desktop extension and the dev configs expect.
    if [[ -z "${MCP_PORT:-}" && -n "$(port_holder 8090)" ]]; then
        for p in $(seq 8091 8099); do
            [[ -z "$(port_holder "$p")" ]] && { export MCP_PORT=$p; break; }
        done
        echo "port 8090 is in use by $(port_holder 8090); mcp-dsagent goes to ${MCP_PORT:-?} instead" >&2
        PORTS[3]="MCP_PORT:${MCP_PORT:-8090}"
    fi
    busy=0
    for entry in "${PORTS[@]}"; do
        var="${entry%%:*}"; port="${entry#*:}"
        holder=$(port_holder "$port")
        if [[ -n "$holder" ]]; then
            printf '\033[31m✗\033[0m port %s is in use by %s (set %s to another port)\n' "$port" "$holder" "$var" >&2
            busy=1
        fi
    done
    [[ "$busy" == 0 ]] || { echo "Free those ports (e.g. stop the dev agents) or move the example, then run this again." >&2; exit 1; }
fi

if [[ -z "${MCP_PORT:-}" && "$running" != 0 ]]; then
    MCP_PORT=$(docker compose port mcp-dsagent 8090 2>/dev/null | awk -F: '{print $NF}' | head -1)
    export MCP_PORT=${MCP_PORT:-8090}
fi
docker compose up -d --build --wait
./onboard.sh
