# Example dataspace

A complete dataspace on your machine, with mcp-dsagent in front of it: one command, and Claude can ask
the provider for data.

```mermaid
flowchart LR
    LLM["Claude Code / Claude Desktop<br/>any MCP client"] -->|"MCP over HTTP<br/>:8090/mcp (bearer)"| MCP["mcp-dsagent<br/>console :8090/ui/"]
    MCP -->|"management API"| CON["consumer ds-agent<br/>:1100"]
    CON <-->|"DSP 2025-1<br/>GNAP tokens"| PRO["provider ds-agent<br/>:1200"]
    PRO -->|"http+pull<br/>connector"| DATA["data-service<br/>Madrid daily weather"]
    HEIM["Heimdall authority<br/>:1500"] -.->|"DataSpaceParticipant VC<br/>(OID4VCI)"| CON
    HEIM -.-> PRO
    subgraph internal["internal only"]
        direction TB
        DB[("Postgres x3")]
        RD[("Redis Stack x2")]
        W["Fafnir wallets x3"]
    end
    CON --- internal
    PRO --- internal
    HEIM --- internal
```

| Service | Image | Host port |
|---|---|---|
| `heimdall` (+ db, wallet) | `quay.io/eunomia_upm/heimdall:latest` | 1500 |
| `provider` (+ db, redis, wallet) | `quay.io/eunomia_upm/ds-agent:dev-future` | 1200 |
| `consumer` (+ db, redis, wallet) | `quay.io/eunomia_upm/ds-agent:dev-future` | 1100 |
| `data-service` | `python:3.12-alpine`, [services/data_service.py](services/data_service.py) | none |
| `mcp-dsagent` | built from the repository `Dockerfile` (target `server`) | 8090 |

Databases, Redis and wallets are not published. The compose project is `mcp-dataspace` and no container has a
fixed name, so the stack does not collide with other Eunomia containers you may be running.

## Prerequisites

- Docker with Compose v2. On Apple silicon the ds-agent, Heimdall and Fafnir images run under amd64
  emulation (enable Rosetta in Docker Desktop for speed).
- `curl`, `jq`; `openssl` and `python3` for the local credential fallback (see below).
- Free host ports 1100, 1200 and 1500 (override with `CONSUMER_PORT`, `PROVIDER_PORT`, `HEIMDALL_PORT`).
  Stop the ds-protocol dev agents first: they use the same ports. mcp-dsagent takes 8090, or the next
  free port up to 8099 when 8090 is busy (`MCP_PORT` fixes it).

## Run it

```sh
task example:up                  # from the repository root; or examples/dataspace/up.sh
```

About a minute and a half the first time, plus image pulls. `up.sh` checks the host ports and says which
process holds a busy one, builds and starts the stack, waits until every service is healthy and runs
`onboard.sh`. The last line prints the MCP endpoint. Running it again on a running stack is safe.
`task example:down` removes everything, volumes included.

`onboard.sh` does what a dataspace operator would:

1. links the three Fafnir wallets;
2. gets the consumer and the provider a `DataSpaceParticipant` credential (OID4VCI from Heimdall);
3. connects consumer and provider both ways (GNAP grant + OID4VP presentation);
4. publishes `urn:dataset:madrid-daily-weather` in the provider catalog: a dataset, an `http+pull`
   distribution, an open `use` offer and a connector that pulls `http://data-service:8080/weather`
   (100 rows: `date`, `temperature_c`, `temperature_max_c`, `temperature_min_c`, `rain_mm`, `humidity_pct`,
   `wind_kmh`; it accepts `from`, `to` and `limit` query parameters);
5. widens the consumer's grant to that dataset (GNAP4DS grants name each dataset they read).

The provider agrees open offers and starts `http+pull` transfers on its own, so no one has to approve anything.

Tokens (example defaults, override in the environment or a `.env` file next to `docker-compose.yaml`):

| Variable | Default | Used for |
|---|---|---|
| `MCPDS_TOKEN` | `dataspace-example-token` | `Authorization: Bearer` on `/mcp` |
| `MCPDS_ADMIN_TOKEN` | `dataspace-example-admin` | the console at `/ui/` and the admin API |

The agents run without Keycloak: with no `oauth` section in their config every management call is the root
admin, which is what mcp-dsagent's `connector.auth.mode: none` expects. Never expose this stack.

## Connect Claude

**Claude Code**

```sh
claude mcp add --transport http dataspace http://localhost:8090/mcp \
  --header "Authorization: Bearer dataspace-example-token"
```

**Claude Desktop**: bridge the HTTP endpoint with `mcp-remote` (needs Node.js). In
`~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "dataspace": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "http://localhost:8090/mcp",
               "--header", "Authorization: Bearer dataspace-example-token"]
    }
  }
}
```

Restart Claude Desktop.

**Claude Desktop extension** (`.mcpb` 0.2.1 or later): its defaults already fit this example, consumer
`http://127.0.0.1:1100` and provider `provider-a=http://127.0.0.1:1200`. mcp-dsagent negotiates at the
address the consumer registered for that provider (`http://provider:1200`) and reads the consumer's pull
proxy at the consumer URL you configured, so the Docker host names never need to resolve on your machine.

**Console**: <http://localhost:8090/ui/>, sign in with the admin token. It shows every tool call, the
ds-agent calls behind it, the contracts and transfers, and has a tool playground.

**Without a client**: `./mcp-call.sh --list` and `./mcp-call.sh <tool> '<json>'` call the MCP endpoint with
curl, e.g. `./mcp-call.sh list_datasets '{"provider":"weather-provider"}'`.

## Things to ask

- *Which providers can I reach, and what data does weather-provider offer?*
- *Show me the temperature in Madrid for the first two weeks of August.*
- *Was July wetter than June? Use the rain column.*
- *Chart the daily max and min temperature and tell me the hottest day.*
- *What contracts do I hold now? Close the open transfer when you are done.*

The first read negotiates the contract and opens the transfer (a few seconds); later reads reuse them.
Results come with a line-chart hint (`MCPDS_TOOLS_VISUALIZATIONS` in `docker-compose.yaml`), which hosts with
MCP Apps render as a chart.

## Tear down

```sh
docker compose down -v     # removes containers, volumes (databases, vaults, audit store) and the network
```

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `onboard.sh` prints `Heimdall refused ... falling back to the local dev issuer` | The published `heimdall:latest` (main-36a4f4d, November) predates the HTTP-signature changes of the December ds-agent, so Heimdall rejects the agents' GNAP request (`Invalid Signature`). The script then signs the `DataSpaceParticipant` VCs with a throwaway key and stores them in the wallets; the agents accept any issuer, so the rest is identical. For real OID4VCI issuance build Heimdall from its repository (`docker build -f deployment/Dockerfile --build-arg RUST_VERSION=1.91.0 -t heimdall:local .`) and start with `HEIMDALL_IMAGE=heimdall:local HEIMDALL_PLATFORM=linux/arm64` (or `linux/amd64`), then `AUTHORITY_MODE=heimdall ./onboard.sh`. |
| A service stays `starting` or `unhealthy` | `docker compose ps`, then `docker compose logs <service>`. Under emulation the first start of the agents can take a minute. `Conflict with the stored catalog` errors about policy templates on a restart are harmless. |
| `query_data_service` answers `not_found` / `403 no access to this` | The consumer's grant does not name the dataset. Re-run `./onboard.sh` (step 5); datasets you publish yourself need the same `POST /api/v1/peer-connection/request/{grant}/access {"dataset": ...}`. |
| `pending` from `negotiate_access` or `query_data_service` | The provider has not agreed yet; ask again. With the open offer of this example it agrees within a second. |
| Second read on a transfer fails with 500 | You are using a Redis without RedisJSON. Keep `REDIS_IMAGE` on `redis/redis-stack-server`. |
| `onboard.sh` fails halfway | Run it again; finished steps are skipped. To start over, `docker compose down -v`. |
| `up.sh` says a port is in use | It names the process. Stop it (often the ds-protocol dev agents or a dev Heimdall), or move the example with `CONSUMER_PORT`, `PROVIDER_PORT`, `HEIMDALL_PORT` or `MCP_PORT`; `onboard.sh` and `mcp-call.sh` follow the same variables. |
| `/mcp` answers 404 on `127.0.0.1:8090` | Another process (for instance the Claude Desktop extension's console) holds `127.0.0.1:8090` while Docker listens on `*:8090`. `up.sh` avoids it by moving mcp-dsagent to a free port; use the endpoint it prints. |
| `ds-agent` image too new or too old | Pin one with `EUNOMIA_IMAGE=quay.io/eunomia_upm/ds-agent:<tag>`; the example was tested with `dev-future` of 2026-12-10 (`sha-d2af314`). |

## What is in this folder

| Path | Content |
|---|---|
| `docker-compose.yaml` | The stack |
| `up.sh` | Port check, `docker compose up --wait` and onboarding in one go |
| `onboard.sh` | Onboarding and catalog registration |
| `mcp-call.sh` | Calls an MCP tool from the shell |
| `config/` | ds-agent, Heimdall and Fafnir configuration |
| `env/` | Dev database credentials and dev-vault variables |
| `vault/` | Dev-only `.example` key material, copied into a volume at start (`is_vault_real: false`) |
| `static/` | ODRL policy templates and placeholder OpenAPI files the agents need to boot |
| `services/data_service.py` | The mock data service |

Everything under `env/` and `vault/` is public example material from the ds-protocol and Heimdall
repositories. Do not reuse it anywhere else.
