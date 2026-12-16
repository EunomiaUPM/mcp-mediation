# Experiment 1: Conformance Suite, Race Safety, Coverage, and Golden Schemas

## Objective

Verify that the `mcp-dsagent` mediation layer satisfies all 48 functional and non-functional requirements defined for the reference implementation (`TRACEABILITY.md`), executes cleanly under the Go race detector, enforces versioned MCP tool contracts via golden schema verification (`RNF-16`), and achieves at least 80% statement coverage across the connector-agnostic domain core (`internal/core/`, `RNF-17`).

## Prerequisites

- Go 1.24+ (tested on Go 1.27.5, `darwin/arm64`).
- No external Docker containers or network services are required; the conformance harness runs against in-process stateful fakes and OpenAPI contract fixtures.

## How to Run

```bash
chmod +x run.sh
./run.sh
```

## What It Executes

1. `go vet ./...` — static analysis across all packages.
2. `go test -race -count=1 -v ./...` — full unit, adapter, OpenAPI contract, and conformance test suites with race detection enabled.
3. `go test -count=1 -v ./conformance/ -run '^TestT_'` — isolated requirement conformance run.
4. `go test -count=1 -v ./internal/mcpserver/ -run GoldenToolSchemas` — verifies that published MCP input/output JSON Schemas match the versioned golden contract (`tools.schema_version`).
5. Statement coverage measurement for `internal/core/` (`RNF-17`) and repository-wide packages.

## Outputs (`results/`)

- `results/summary.json` — machine-readable summary of test counts, race pass status, coverage percentages, and traceability status.
- `results/test-output.txt` — complete verbose Go test log.
- `results/conformance-output.txt` — requirement conformance test log (`TestT_*`).
- `results/golden-output.txt` — golden schema contract verification log.
- `results/core-coverage.txt` / `results/all-coverage.txt` — per-function coverage breakdown.
