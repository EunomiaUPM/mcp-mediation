#!/usr/bin/env bash
# Builds the Claude Desktop extension: a universal macOS binary with the console, packed as bin/mcp-dsagent.mcpb.
set -euo pipefail
cd "$(dirname "$0")/../.."

VERSION="${VERSION:-0.1.0}"
MCPB="npx --yes @anthropic-ai/mcpb@2.1.2"
OUT=bin/mcpb
LDFLAGS="-s -w -X main.version=${VERSION}"

rm -rf "$OUT" && mkdir -p "$OUT/server"
[ -f internal/webui/dist/index.html ] || { echo "console not built: run task build:gui first" >&2; exit 1; }

for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -tags gui -ldflags="$LDFLAGS" \
    -o "$OUT/mcp-dsagent-$arch" ./cmd/mcp-dsagent
done
lipo -create -output "$OUT/server/mcp-dsagent" "$OUT/mcp-dsagent-arm64" "$OUT/mcp-dsagent-amd64"
rm "$OUT"/mcp-dsagent-*

cp gui/public/apple-touch-icon.png "$OUT/icon.png"
# Tool list shown by Claude Desktop before install, taken from the golden schemas.
TOOLS=$(python3 -c '
import json
tools = json.load(open("internal/mcpserver/testdata/tools.golden.json"))
tools = tools if isinstance(tools, list) else tools["tools"]
print(json.dumps([{"name": t["name"], "description": t["description"].split(". ")[0].rstrip(".") + "."} for t in tools]))')
python3 - "$VERSION" "$TOOLS" <<'PY'
import sys
src = open("deploy/mcpb/manifest.json").read()
open("bin/mcpb/manifest.json", "w").write(src.replace("__VERSION__", sys.argv[1]).replace("__TOOLS__", sys.argv[2]))
PY

$MCPB validate "$OUT/manifest.json"
$MCPB pack "$OUT" bin/mcp-dsagent.mcpb
echo "built bin/mcp-dsagent.mcpb (version $VERSION): double-click it to install in Claude Desktop"
