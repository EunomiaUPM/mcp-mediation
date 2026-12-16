# Reproducible Evaluation Suite (`mcp-dsagent` / IEEE IT Professional)

This directory contains the reproducible experimental suite accompanying the revised manuscript *"Bridging LLM Agents and Data Spaces: An Architectural Mediation Approach using the Model Context Protocol"* (*IEEE IT Professional*, `ITPro-2026-02-0040`).

Each experiment lives in an isolated self-contained folder with its own `README.md`, runnable harness (`run.sh` / Go source), and captured outputs (`results/`).

## Experiment Overview

| Folder | Scope | Key Metrics / Evidence | Target Environment |
| --- | --- | --- | --- |
| [`exp1-conformance/`](exp1-conformance/README.md) | Requirement conformance (`TRACEABILITY.md`), race safety (`-race`), golden MCP schema verification (`RNF-16`), and core statement coverage (`RNF-17`) | 48/48 requirements verified, 100% pass under `-race`, core coverage >= 80% | In-process fakes (no Docker needed) |
| [`exp2-reliability-consistency/`](exp2-reliability-consistency/README.md) | Quantitative reliability and determinism over $N = 100$ uncached invocations per operation + $N = 10$ full stateful DSP cycles + token confinement audit | Success/failure rate, SHA-256 canonical payload consistency, SQLite upstream operation sequence determinism, 0 dataplane token leaks | Live Docker dataspace (`examples/dataspace`) |
| [`exp3-performance-overhead/`](exp3-performance-overhead/README.md) | Paired performance overhead benchmark comparing direct consumer `ds-agent` HTTP calls vs. `mcp-dsagent` (`stdio` and Streamable HTTP with Bearer auth), plus cold vs. warm stateful reuse | E2E latency (mean/p50/p95/p99), paired & audit mediator processing overhead (`RNF-13 < 20 ms p95`), throughput (req/s), upstream amplification | Live Docker dataspace + loopback `fake-dsagent` |
| [`exp4-llm-evaluation/`](exp4-llm-evaluation/README.md) | Live 4-turn conversational evaluation with Claude (MCP Streamable HTTP, all built-in tools disabled) | Autonomous tool selection, cold DSP contracting, stateful agreement/transfer reuse, structured error handling, 0 token leaks in LLM context | Live Docker dataspace + Claude CLI |
| [`exp5-policy-revocation/`](exp5-policy-revocation/README.md) | Governance synchronization & runtime revocation edge cases | Catalog offer mutation after agreement finalization (DSP binding semantics), out-of-band transfer termination & in-memory token invalidation, 401 fail-fast (`UNAUTHORIZED`) | Live Docker dataspace + token-protected `fake-dsagent` |

## Quick Start

1. Build the Go binaries from the repository root:

```bash
task build:go
```

2. Run Experiment 1 (no Docker required):

```bash
./experiments/exp1-conformance/run.sh
```

3. Start the isolated local Docker dataspace stack (`Heimdall` + consumer `ds-agent` + provider `ds-agent` + Fafnir SSI wallets + `madrid-daily-weather` data service) on dedicated ports so it does not collide with local development agents:

```bash
cd examples/dataspace
CONSUMER_PORT=21100 PROVIDER_PORT=21200 HEIMDALL_PORT=21500 MCP_PORT=28090 ./up.sh
cd ../..
```

4. Run Experiments 2–5:

```bash
./experiments/exp2-reliability-consistency/run.sh
./experiments/exp3-performance-overhead/run.sh
./experiments/exp4-llm-evaluation/run.sh
./experiments/exp5-policy-revocation/run.sh
```

5. Tear down the Docker dataspace stack when finished:

```bash
cd examples/dataspace && docker compose down -v
```
