#!/usr/bin/env bash
# Runs the paper §VI evaluation against a temporary fake ds-agent and always stops it.
set -euo pipefail
cd "$(dirname "$0")/.."
./bin/fake-dsagent -listen 127.0.0.1:1199 >var/fake-dsagent.log 2>&1 &
pid=$!
trap 'kill $pid 2>/dev/null || true' EXIT
for _ in $(seq 1 50); do curl -sf http://127.0.0.1:1199/health >/dev/null && break; sleep 0.1; done
MCPDS_CONNECTOR_BASE_URL=http://127.0.0.1:1199 \
MCPDS_CONNECTOR_PEERS='[{"alias":"provider-a","did":"did:web:provider.fake","url":"http://provider.fake:1200"}]' \
MCPDS_STORE_DSN="file:var/eval-fake.db" \
  ./bin/mcp-dsagent eval -c deploy/config.example.yaml --provider provider-a --dataset urn:dataset:weather > var/eval-fake.json
echo "report: var/eval-fake.json"
