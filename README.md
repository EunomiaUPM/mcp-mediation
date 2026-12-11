# mcp-dsagent

[![MCP](https://img.shields.io/badge/Model_Context_Protocol-server-0B6E99?style=flat-square)](https://modelcontextprotocol.io)
[![MCP Apps](https://img.shields.io/badge/MCP_Apps-2026--01--26-0B6E99?style=flat-square)](https://github.com/modelcontextprotocol/ext-apps)
[![Dataspace Protocol](https://img.shields.io/badge/Dataspace_Protocol-2025--1-0B6E99?style=flat-square)](https://eclipse-dataspace-protocol-base.github.io/DataspaceProtocol/2025-1/)
[![License: GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue?style=flat-square)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/EunomiaUPM/mcp-mediation/ci.yaml?branch=main&style=flat-square&logo=githubactions&logoColor=white&label=ci)](https://github.com/EunomiaUPM/mcp-mediation/actions/workflows/ci.yaml)
[![Containers](https://img.shields.io/github/actions/workflow/status/EunomiaUPM/mcp-mediation/containers.yaml?branch=main&style=flat-square&logo=docker&logoColor=white&label=containers)](https://github.com/EunomiaUPM/mcp-mediation/actions/workflows/containers.yaml)
[![Release](https://img.shields.io/github/v/release/EunomiaUPM/mcp-mediation?style=flat-square&logo=anthropic&logoColor=white&label=claude%20extension)](https://github.com/EunomiaUPM/mcp-mediation/releases/latest)

[![Go](https://img.shields.io/badge/Go-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev)
[![MCP Go SDK](https://img.shields.io/badge/MCP_Go_SDK-1.9-00ADD8?style=flat-square&logo=go&logoColor=white)](https://github.com/modelcontextprotocol/go-sdk)
[![SQLite](https://img.shields.io/badge/SQLite-003B57?style=flat-square&logo=sqlite&logoColor=white)](https://sqlite.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-4169E1?style=flat-square&logo=postgresql&logoColor=white)](https://www.postgresql.org)
[![OpenTelemetry](https://img.shields.io/badge/OpenTelemetry-425CC7?style=flat-square&logo=opentelemetry&logoColor=white)](https://opentelemetry.io)
[![Prometheus](https://img.shields.io/badge/Prometheus-E6522C?style=flat-square&logo=prometheus&logoColor=white)](https://prometheus.io)
[![React](https://img.shields.io/badge/React-20232A?style=flat-square&logo=react&logoColor=61DAFB)](https://react.dev)

**Ask your dataspace in plain words.** mcp-dsagent lets an LLM such as Claude find datasets, agree to
contracts and read data through an [Eunomia ds-agent](https://github.com/EunomiaUPM/ds-agent), without ever
holding a credential. The connector keeps doing what it does well: identity, ODRL policies, negotiation and
transfer. This server exposes a closed list of eleven safe intents on top of it, validates every argument,
audits every call and keeps the dataplane token to itself.

> "Show me the weather data of provider-a"
>
> Claude calls `query_data_service` once. The server picks the readable distribution, negotiates the
> contract, opens an `http+pull` transfer, reads the rows and answers with a table and a chart.

It is the Go rewrite and extension of [`jaimealruiz/mcp-dsp`](https://github.com/jaimealruiz/mcp-dsp), built
to validate the paper *arXiv 2609.30341*: every requirement maps to a conformance test
([TRACEABILITY.md](TRACEABILITY.md), 48/48 covered).

```mermaid
flowchart LR
    LLM["Claude, ChatGPT, VS Code,<br/>any MCP client"] -->|"MCP: stdio or<br/>Streamable HTTP"| MCP
    subgraph MCP["mcp-dsagent"]
        direction TB
        T["11 tools<br/>validation · rate limit · circuit breakers"]
        V["Data view<br/>(MCP Apps)"]
        A[("Audit store<br/>SQLite / Postgres")]
        C["Admin API + web console"]
    end
    MCP -->|"management API<br/>bearer / OIDC"| CON["Consumer ds-agent"]
    CON <-->|"Dataspace Protocol 2025-1"| PRO["Provider ds-agent(s)"]
    CON -->|"dataplane pull<br/>(token stays server-side)"| PRO
```

## What you get

| | |
|---|---|
| **One call from question to data** | `query_data_service` negotiates, transfers and reads when needed; it reuses agreements and running transfers, and stops to ask when there is a real choice (several distributions, a pending contract). |
| **Tables and charts in the chat** | An [MCP Apps](https://github.com/modelcontextprotocol/ext-apps) view renders results as a sortable table and a line, bar or scatter chart, with buttons to load every row, pick a distribution or close the transfer. Clients without MCP Apps get the plain JSON. |
| **Providers decide how data looks** | A provider can publish `eunomia:visualization` (chart, axes, unit, labels) in its catalog; your own config can override it per dataset. |
| **Every provider you are onboarded with** | `list_providers` merges configured aliases with every participant your ds-agent knows. |
| **Safe by construction** | Closed tool list, strict JSON Schemas, URN and path validation (encoded traversal included), no counter-offers, secrets redacted in logs, store and answers, dataplane token never sent to the model. |
| **Auditable** | Every invocation, every ds-agent call and every negotiation or transfer it started is stored, tagged `eunomia:agent: mcp` on the connector side, with retention and purge. |
| **Operable** | Health and readiness probes, Prometheus metrics, OTLP traces, connection state machine (UP, DEGRADED, UNAUTHORIZED, DOWN) with resource notifications. |
| **A console built in** | Every binary embeds a React console at `/ui/`, on the same port as `/mcp`: overview, invocations with their outbound calls, operations, a tool playground, connector status. |

## Quick start

You need a running consumer ds-agent onboarded with at least one provider. No dataspace at hand? Jump to
[Try it without a dataspace](#try-it-without-a-dataspace).

### Claude Desktop: install the extension

1. Download `mcp-dsagent.mcpb` from the [latest release](https://github.com/EunomiaUPM/mcp-mediation/releases/latest)
   (or build it with `task mcpb`).
2. Double-click it. Claude Desktop asks for the ds-agent URL, the providers (`alias=url, alias2=url`) and,
   if needed, a bearer token.
3. Ask: *"Which datasets does provider-a offer?"*

### Claude Code (or any stdio client)

```sh
task build                       # or: make build
cp deploy/config.example.yaml config.yaml   # point connector.base_url at your ds-agent
claude mcp add dataspace --scope user -- "$PWD/bin/mcp-dsagent" serve -c "$PWD/config.yaml"
```

The same binary works in Cursor, VS Code, Antigravity and any client that launches stdio servers.

### A shared server over HTTP

```sh
docker run --rm -p 8090:8090 \
  -e MCPDS_CONNECTOR_BASE_URL=http://host.docker.internal:1100 \
  -e MCPDS_SERVER_HTTP_AUTH_TOKENS=change-me \
  -e MCPDS_ADMIN_TOKEN=change-me-too \
  ghcr.io/eunomiaupm/mcp-mediation/server:latest
```

MCP is served at `http://localhost:8090/mcp` and the console at `http://localhost:8090/ui/`, each behind its own
token. Under stdio the console listens on `127.0.0.1:9464`.

### Try it without a dataspace

```sh
task docker:up      # or: make docker-up
```

Starts mcp-dsagent next to `fake-dsagent`, a simulated consumer and provider with a mock data service.

### A whole dataspace in Docker

```sh
task example:up     # Heimdall, provider and consumer ds-agents, a weather data service and mcp-dsagent
```

Onboards both agents, publishes a dataset and serves MCP and the console on port 8090. See
[examples/dataspace](examples/dataspace/README.md).

## Tools

| Tool | What it does |
|---|---|
| `connector_status` | Connection state, identity, DSP versions and circuits; the first call when something fails |
| `list_providers` | Configured aliases plus onboarded participants |
| `list_datasets` | Paginated search of a provider catalog |
| `get_dataset_metadata` | Offers, distributions, visualization hint and existing contract or transfer |
| `negotiate_access` | Accept a published offer; reuses agreements and open negotiations |
| `get_negotiation` | State and chronological history of a negotiation |
| `list_agreements` | Agreements held by this connector |
| `start_transfer` | Open an `http+pull` transfer on an agreement |
| `get_transfer` | Transfer and dataplane state, never the token |
| `query_data_service` | Read data, doing whatever is missing first; `max_rows`, `path`, `params`; renders the data view |
| `stop_transfer` | Complete or terminate a transfer; idempotent |

Errors carry a stable `code`, a `hint`, `retryable` and, for composite calls, the ids already obtained
so the client can resume. Full reference: [docs/02-herramientas.md](docs/02-herramientas.md).

## Configuration

One YAML file ([deploy/config.example.yaml](deploy/config.example.yaml)); every key can be overridden with
`MCPDS_<PATH>`, for example `MCPDS_CONNECTOR_BASE_URL` or `MCPDS_TOOLS_APPS=false`.

```yaml
connector:
  base_url: http://127.0.0.1:1100
  auth: { mode: none }            # none, static (bearer) or oidc
  peers:
    - { alias: provider-a, url: http://127.0.0.1:1200 }
server:
  transport: stdio                # or http, with bearer tokens or OAuth
tools:
  visualizations:
    - { dataset_id: "urn:dataset:…", chart: line, x: date, y: [temperature] }
```

`mcp-dsagent config print` shows the effective configuration with secrets masked.

## Development

| Command | |
|---|---|
| `task build` / `make build` | The console, then `bin/mcp-dsagent` (serving it) and `bin/fake-dsagent`; needs pnpm |
| `task build:go` | Go only, reusing the last console build |
| `task test` / `make test` | Race tests, tool-schema golden file and conformance suite |
| `task trace` | Regenerate [TRACEABILITY.md](TRACEABILITY.md) |
| `task mcpb` | Claude Desktop extension in `bin/mcp-dsagent.mcpb` |
| `task docs:manual` | User manual PDF (tectonic) |
| `mcp-dsagent tool call <name> '<json>'` | Call a tool from the shell, without an LLM |
| `mcp-dsagent eval` | The paper's deterministic evaluation sequence |

CI runs formatting, vet, race tests, traceability and `govulncheck`, builds the console, and publishes
multi-arch images (`server`, `fake-dsagent`) to GHCR. A `v*` tag also attaches the `.mcpb` extension, the
manual and the design document to the release.

## Documentation

- [User manual (PDF)](docs/manual/manual.pdf): install, connect Claude, configuration reference, console,
  operation, security, troubleshooting.
- [Design document (PDF)](docs/mcp-dsagent-diseno.pdf) and its sources in [docs/](docs/README.md):
  requirements, tools, flows, architecture, validation and open items.

## License

[GPL-3.0](LICENSE), like the Eunomia ds-agent. Developed by [EunomiaUPM](https://github.com/EunomiaUPM).
