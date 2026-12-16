# Experiment 5: Governance Synchronization and Runtime Revocation Edge Cases

## Objective

Empirically validate governance synchronization behavior across the LLM, mediation layer, and dataspace connector layers (directly addressing Reviewer 1, Comment #6):

- **Scenario 5A — Catalog Offer Mutation After Agreement Finalization:** Demonstrates the Dataspace Protocol (DSP) binding model: ODRL offer policies published in a dataset catalog govern *new* contract negotiations, whereas an already-finalized `ContractAgreement` remains authoritative for ongoing data transfers regardless of subsequent catalog edits. Simultaneously verifies that `get_dataset_metadata` immediately exposes mutated catalog offers and that `negotiate_access` re-reads authoritative provider offers before dispatching `ContractRequestMessage`, rejecting stale offer identifiers.
- **Scenario 5B — Out-of-Band Transfer Termination and Token Invalidation:** Terminates an active `http+pull` transfer directly at the connector API (bypassing `mcp-dsagent` while the mediator still caches the dataplane pull token in memory). Verifies that the subsequent `query_data_service` call serves zero stale data, invalidates the cached pull token, and returns a structured non-retryable MCP error.
- **Scenario 5C — Out-of-Band Connector Credential Revocation:** Connects `mcp-dsagent` with an invalid/revoked bearer token against a token-protected connector and verifies immediate `UNAUTHORIZED` state transition with fail-fast rejection (`connector_unauthorized`, < 50 ms).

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

## Outputs (`results/`)

- `results/policy_revocation_summary.json` — structured pass/fail report with agreement/transfer IDs, row counts before/after catalog mutation, stale offer rejection code, out-of-band termination rejection latency, and fail-fast authorization metrics.
