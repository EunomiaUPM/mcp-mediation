# Experiment 4: Live Multi-Turn LLM Evaluation (Claude via MCP Streamable HTTP)

## Objective

Demonstrate and quantitatively trace an actual production LLM autonomously discovering, negotiating access to, querying, and handling errors against a governed dataspace through `mcp-dsagent` (directly addressing Reviewer 2's request for LLM-in-the-loop evaluation and deeper Claude integration analysis).

## Evaluation Design

Claude is launched via Claude Code CLI (`--tools ""` disables all local shell/file tools; `--strict-mcp-config` restricts tool access exclusively to `mcp-dsagent` over Streamable HTTP with Bearer authentication) against the live Docker dataspace (`urn:dataset:madrid-daily-weather`). Four sequential conversational turns are executed within a single session (`--resume`):

1. **Turn 1 — Federated Discovery:** Ask which providers are reachable and what datasets `weather-provider` publishes (verifies `list_providers` / `list_datasets` discovery without prior dataspace protocol knowledge).
2. **Turn 2 — Cold Governed Access:** Request daily Madrid weather readings for `from=2026-08-01` to `to=2026-08-07` and compute the peak maximum temperature (triggers autonomous stateful orchestration: ODRL offer resolution -> DSP contract negotiation -> agreement verification -> `http+pull` transfer -> dataplane proxy fetch).
3. **Turn 3 — Follow-up Query (Stateful Reuse):** Query July 2026 (`from=2026-07-01`, `to=2026-07-31`) on the same dataset and report total rainfall and wettest day (verifies reuse of the active `ContractAgreement` and `STARTED` transfer with zero redundant negotiations).
4. **Turn 4 — Structured Error Handling:** Request metadata for a nonexistent dataset (`urn:dataset:nonexistent-sensor-999`) and verify structured `isError: true` propagation (`not_found`, `retryable: false`) without hallucinated data.

## Prerequisites

- Live local Docker dataspace stack (`examples/dataspace`) running on ports `21100`/`21200`.
- Authenticated `claude` CLI (or alternatively Claude Desktop with the `.mcpb` extension built via `task mcpb`, pointing at `http://127.0.0.1:21100`).

## How to Run

```bash
chmod +x run.sh
./run.sh
```

## Outputs (`results/`)

- `results/llm_evaluation_summary.json` — model ID, per-turn answers/durations/token usage, ordered SQLite `invocations` and `operations` audit trail, total upstream calls, and zero-token-leak verification across both LLM transcripts and SQLite tables.
- `results/turn1.json` .. `results/turn4.json` — full raw JSON turn outputs from Claude.
- `results/admin_invocations.json` / `results/admin_operations.json` / `results/admin_status.json` — snapshots exported from the `mcp-dsagent` Admin API.
