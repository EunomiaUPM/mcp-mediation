# Experiment 2: Quantitative Reliability, Consistency, and Token Confinement (N = 100)

## Objective

Provide quantitative reliability and determinism measurements across repeated invocations under identical conditions (directly addressing Reviewer 1, Comment #4):

1. **Request Success and Failure Rates ($N = 100$):** Measure completion rates across 100 repeated uncached end-to-end invocations of:
   - `list_datasets` (federated DSP `CatalogRequestMessage` with `catalog.cache_ttl=0s`),
   - `get_dataset_metadata` (DSP `DatasetRequestMessage`), and
   - `query_data_service` (governed `http+pull` dataplane proxy fetch).
2. **Response and Operation Consistency:** Strip only volatile per-invocation ULIDs (`meta.invocation_id`) and verify SHA-256 canonical payload consistency across all 100 repetitions, alongside SQLite audit verification (`invocations` and `upstream_calls`) confirming identical ordered upstream HTTP operation sequences.
3. **Stateful DSP Lifecycle Repeatability ($N = 10$ cycles):** Execute 10 consecutive full cycles (`negotiate_access` -> `start_transfer` -> `query_data_service` -> `stop_transfer`) verifying deterministic agreement reuse and identical data retrieval.
4. **Dataplane Token Confinement Verification:** Retrieve the active dataplane pull token directly from the consumer connector and scan all MCP JSON responses and SQLite audit tables (`invocations`, `upstream_calls`, `operations`) to confirm zero token leaks.

## Prerequisites

Start the full local Docker dataspace stack (`examples/dataspace`, which deploys Heimdall, consumer `ds-agent`, provider `ds-agent`, Fafnir wallets, GNAP4DS mutual onboarding, and the `madrid-daily-weather` data service):

```bash
cd ../../examples/dataspace
CONSUMER_PORT=21100 PROVIDER_PORT=21200 HEIMDALL_PORT=21500 MCP_PORT=28090 ./up.sh
```

## How to Run

```bash
chmod +x run.sh
./run.sh
```

Optional environment overrides: `CONSUMER_URL`, `PROVIDER_URL`, `MCP_ADDR`, `N_REQUESTS` (default `100`), `N_CYCLES` (default `10`).

## Outputs (`results/`)

- `results/reliability_summary.json` — aggregated success rates, payload consistency percentages, upstream audit determinism, latencies (mean/p50/p95), stateful cycle statistics, and token leak counts.
- `results/reliability_runs.csv` — per-request trace (`workload,iteration,tool,ok,latency_ms,payload_hash,invocation_id,error`).
