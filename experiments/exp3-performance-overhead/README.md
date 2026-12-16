# Experiment 3: Performance Overhead Benchmark (With vs. Without Mediation Layer)

## Objective

Quantify the practical runtime cost introduced by the MCP architectural mediation layer (directly addressing Reviewer 1, Comment #5):

1. **Paired Comparison With vs. Without Mediation ($N = 100$ measured requests + 10 warmup):**
   - `direct_http` — direct HTTP calls to the consumer `ds-agent` DSP RPC and dataplane proxy endpoints (no mediation layer).
   - `mcp_stdio` — equivalent invocations via `mcp-dsagent` over JSON-RPC 2.0 `stdio` transport (with `catalog.cache_ttl=0s` and SQLite audit active).
   - `mcp_http` — equivalent invocations via `mcp-dsagent` over Streamable HTTP with Bearer authentication, full 9-stage governance pipeline, and SQLite audit active.
2. **Metrics Reported:** End-to-end latency (mean, p50, p95, p99, min, max), paired mediator overhead ($\Delta t_{\text{p50}}$ and $\Delta t_{\text{mean}}$), internal mediator self-processing time extracted from SQLite audit telemetry ($t_{\text{invocation}} - \sum t_{\text{upstream}}$, verifying `RNF-13 < 20 ms p95`), sustained sequential throughput (req/s), and average upstream calls per tool invocation.
3. **Two Complementary Environments:**
   - **`real-dataspace`:** Full Docker deployment (`examples/dataspace`: Heimdall + consumer `ds-agent` + provider `ds-agent` + Fafnir wallets + `madrid-daily-weather` backend) to measure realistic end-to-end overhead in a governed dataspace.
   - **`fake-dsagent`:** Local loopback connector (`bin/fake-dsagent`) to isolate pure sub-millisecond mediator processing overhead without database or Docker emulation variance.
4. **Cold vs. Warm Stateful Reuse Analysis:** Measures 5 runs each of (a) cold DSP flow (`negotiate_access` + `start_transfer` + `query_data_service`), (b) warm agreement reuse (`query_data_service` starting a new `http+pull` transfer on an existing agreement), and (c) hot transfer reuse (`query_data_service` reusing an active `STARTED` transfer), including upstream HTTP call amplification.

## Prerequisites

Start the full local Docker dataspace stack (`examples/dataspace`):

```bash
cd ../../examples/dataspace
CONSUMER_PORT=21100 PROVIDER_PORT=21200 HEIMDALL_PORT=21500 MCP_PORT=28090 ./up.sh
```

## How to Run

```bash
chmod +x run.sh
./run.sh
```

Optional overrides: `CONSUMER_URL`, `PROVIDER_URL`, `N_REQUESTS` (default `100`), `WARMUP` (default `10`).

## Outputs (`results/`)

- `results/overhead_summary.json` — combined summary across both `real-dataspace` and `fake-dsagent`.
- `results/overhead_real.json` / `results/overhead_fake.json` — per-environment JSON summaries.
- `results/overhead_real_raw.csv` / `results/overhead_fake_raw.csv` — per-request latency samples for plotting.
