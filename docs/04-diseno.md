# 04 · Diseño de software

## 1. Vista general

```mermaid
flowchart LR
    subgraph clients[Clientes MCP]
        CD[Claude Desktop / Code]
        EV[eval client]
    end
    subgraph mcpds[mcp-dsagent]
        direction TB
        IN[Entrada<br/>mcp stdio / streamable HTTP<br/>admin HTTP]
        PIPE[Pipeline<br/>allowlist · rate limit · validación<br/>guard conexión · auditoría · truncado]
        CORE[Núcleo<br/>casos de uso + dominio]
        OUT[Salida<br/>dsagent HTTP client · token source<br/>store · clock]
        IN --> PIPE --> CORE --> OUT
    end
    DS[(ds-agent consumidor)]
    DB[(SQLite / Postgres)]
    KC[Keycloak]
    OT[OTel Collector]
    CD -- stdio/HTTP --> IN
    EV -- stdio --> IN
    OUT -- HTTP + traceparent --> DS
    OUT --> DB
    OUT --> KC
    mcpds -. OTLP .-> OT
```

Regla única de dependencias: **`core` no importa nada de `adapters`** ni librerías de transporte, SQL u OTel (salvo
`context`). Los adaptadores implementan interfaces declaradas en `core`. `cmd` cablea todo. No se impone un nombrado
concreto (ni `ports/`, ni `usecases/`): las interfaces viven junto al código que las consume.

## 2. Estructura del repositorio

```
mcp-dsagent/
├── cmd/mcp-dsagent/main.go          # cobra: serve | eval | migrate | config print | version
├── internal/
│   ├── config/                      # Viper: defaults, carga, validación, enmascarado
│   ├── core/                        # dominio + casos de uso (sin dependencias de infraestructura)
│   │   ├── model.go                 # Dataset, Offer, Distribution, Negotiation, Agreement, Transfer, ConnectorStatus
│   │   ├── errors.go                # Error tipado {Code, Msg, Retryable, Hint, Cause}
│   │   ├── interfaces.go            # Connector, Store, TokenSource, Clock (los "puertos")
│   │   ├── discovery.go             # list_providers, list_datasets, get_dataset_metadata
│   │   ├── contracting.go           # negotiate_access, get_negotiation, list_agreements
│   │   ├── access.go                # start_transfer, get_transfer, query_data_service, stop_transfer
│   │   ├── status.go                # máquina de estados de conexión + prober
│   │   ├── peers.go                 # resolución alias/DID → dirección DSP
│   │   └── wait.go                  # polling con backoff hasta estado estable
│   ├── dsagent/                     # adaptador HTTP al ds-agent
│   │   ├── client.go                # http.Client, auth, traceparent, retries, breaker, mapeo de errores
│   │   ├── catalog.go               # RPC catálogo + catálogo local (JSON-LD)
│   │   ├── negotiation.go
│   │   ├── transfer.go
│   │   ├── dataplane.go             # info + proxy
│   │   ├── health.go
│   │   ├── jsonld.go                # decodificación tolerante (string|[]|{@value}), prefijos dcat/dct/odrl
│   │   └── testdata/                # respuestas reales capturadas para tests de contrato
│   ├── auth/                        # TokenSource: none, static, oidc (x/oauth2)
│   ├── store/
│   │   ├── sqlite/                  # modernc.org/sqlite (sin CGO)
│   │   ├── postgres/                # pgx
│   │   ├── migrations/              # *.sql embebidos (goose), comunes a ambos dialectos cuando es posible
│   │   └── writer.go                # escritura asíncrona en batch
│   ├── mcpserver/                   # adaptador MCP (modelcontextprotocol/go-sdk)
│   │   ├── server.go                # construcción, transportes, serverInfo
│   │   ├── tools.go                 # registro de la lista cerrada; tipos In/Out → JSON Schema
│   │   ├── pipeline.go              # middleware de gobierno y auditoría
│   │   ├── resources.go             # dsagent://status, dsagent://invocations/recent
│   │   └── schemas_test.go          # test golden de esquemas
│   ├── admin/                       # HTTP admin: health, metrics, consultas de auditoría
│   └── telemetry/                   # slog + OTel (traces, metrics) + exportador Prometheus
├── eval/                            # cliente de evaluación determinista (paper §VI)
├── mockdata/                        # servicio de datos mock (paper §VI)
├── deploy/
│   ├── config.example.yaml
│   ├── docker-compose.yaml          # mcp-dsagent + mock + (opcional) stack ds-protocol/examples
│   └── Dockerfile                   # distroless static
└── docs/
```

## 3. Núcleo

### 3.1 Interfaces (puertos)

```go
// Connector is everything the core needs from the ds-agent; one HTTP adapter implements it.
type Connector interface {
    // Health
    Probe(ctx context.Context) (ProbeResult, error)

    // Discovery
    PeerCatalog(ctx context.Context, peer Peer, noCache bool) (Catalog, error)
    PeerDataset(ctx context.Context, peer Peer, datasetID string) (Dataset, error)
    LocalDatasets(ctx context.Context, page PageReq) (Page[Dataset], error)
    LocalDataset(ctx context.Context, datasetID string) (Dataset, error)
    DataService(ctx context.Context, id string) (DataService, error)
    KnownParticipants(ctx context.Context) ([]Participant, error)

    // Contracting
    RequestContract(ctx context.Context, peer Peer, offer Offer) (Negotiation, error)
    GetNegotiation(ctx context.Context, id string) (Negotiation, error)
    VerifyAgreement(ctx context.Context, negotiationID string) error
    LastOffer(ctx context.Context, negotiationID string) (Offer, error)
    AgreementForNegotiation(ctx context.Context, negotiationID string) (Agreement, error)
    ListAgreements(ctx context.Context, f AgreementFilter, page PageReq) (Page[Agreement], error)

    // Transfer + data
    RequestTransfer(ctx context.Context, peer Peer, agreementID string) (Transfer, error)
    GetTransfer(ctx context.Context, id string) (Transfer, error)
    CompleteTransfer(ctx context.Context, id string) error
    TerminateTransfer(ctx context.Context, id, reason string) error
    DataplaneAccess(ctx context.Context, transferID string) (DataplaneAccess, error) // includes secret token
    FetchData(ctx context.Context, acc DataplaneAccess, req DataRequest) (DataResponse, error)
    FetchDirect(ctx context.Context, endpoint string, req DataRequest) (DataResponse, error)
}

type Store interface {
    RecordInvocation(ctx context.Context, inv Invocation) error           // insert/update by ID
    RecordUpstreamCalls(ctx context.Context, calls []UpstreamCall) error
    ListInvocations(ctx context.Context, f InvocationFilter) ([]Invocation, error)
    GetInvocation(ctx context.Context, id string) (Invocation, []UpstreamCall, error)

    UpsertOperation(ctx context.Context, op Operation) error
    FindOperation(ctx context.Context, q OperationQuery) (*Operation, error)
    ListOperations(ctx context.Context, f OperationFilter) ([]Operation, error)

    RecordProbe(ctx context.Context, p ProbeResult) error
    RecordTransition(ctx context.Context, t StateTransition) error
    LastStatus(ctx context.Context) (*ConnectorStatus, error)

    Purge(ctx context.Context, before time.Time) (int64, error)
}

type TokenSource interface {
    Token(ctx context.Context) (Token, error) // Token{Value, ExpiresAt}; empty Value in mode none
    Invalidate()
}
```

`Clock` (`Now`, `After`) solo para tests deterministas de polling y prober.

### 3.2 Servicios

Tres structs con dependencias inyectadas: `Discovery`, `Contracting`, `Access`, más `StatusMonitor`. Cada método
público corresponde a una herramienta y recibe/devuelve tipos de `core` (no los del SDK MCP). Ejemplo:

```go
func (c *Contracting) NegotiateAccess(ctx context.Context, in NegotiateInput) (NegotiateOutput, error)
```

Reglas de núcleo que **sí** viven aquí (secuenciación, no gobierno):
- Resolución de peer y reutilización de operaciones (idempotencia por clave).
- Releer la oferta exacta del catálogo antes de negociar (el LLM solo aporta `offer_id`).
- Esperar estados con `wait.Until(ctx, clock, fetch, isStable, backoff)`.
- Filtrado/paginación del catálogo RPC y caché TTL por peer.
- Decisión de `auto_verify` / `auto_contract` según config; nunca aceptar contraofertas.

### 3.3 Estado de conexión

`StatusMonitor` mantiene el estado en memoria (`atomic.Pointer[ConnectorStatus]`), corre el prober como goroutine con
`Clock`, aplica la máquina de F6 y publica transiciones por un canal al que se suscriben: store, métricas y recurso MCP.
El pipeline consulta `StatusMonitor.Gate()` antes de cada herramienta que llama al conector.

## 4. Adaptador del ds-agent

- `http.Client` con `otelhttp.NewTransport` (spans cliente + `traceparent`), timeouts por tipo:
  `connect 3s`, `request 15s`, `dataplane 60s`.
- Auth: cabecera `connector.auth.header` (def. `Authorization` con `Bearer `; alternativa `x-eunomia-user-token`).
  Un 401 invalida el token y reintenta **una** vez.
- Reintentos: solo GET, 3 intentos, backoff exponencial 200 ms, en 502/503/504 y errores de red.
- Circuit breaker por host (`sony/gobreaker`): abre tras 5 fallos en 30 s; medio-abierto a 20 s.
- Mapeo de errores: cuerpo `{message, error_code, reasons[]}` o DSP `{code, reason[]}` → `core.Error` con código de la
  tabla de [02-herramientas.md](02-herramientas.md). Cuerpos > 4 KiB se recortan en el mensaje.
- JSON-LD: el ds-agent responde JSON-LD compacto con contexto conocido. Se decodifica con structs tolerantes (un tipo
  `LangString`/`OneOrMany[T]`) aceptando `title` o `dct:title`, valores como string, array u objeto `@value`. No se usa
  un procesador JSON-LD completo; si aparecen variaciones se añade `piprate/json-gold` solo para `compact` con el
  contexto fijo.
- Cada llamada genera un `UpstreamCall{method, route_template, status, duration, attempt, error}` que se adjunta a la
  invocación vía `context`. Se guarda la **plantilla** de ruta (`/negotiation-processes/{id}`), no la URL con IDs ni
  query.
- Token de dataplane: `DataplaneAccess.Token` es un tipo `secret.String` cuyo `String()`/`MarshalJSON` devuelve
  `"[redacted]"`. Caché en memoria por `transfer_id`, invalidada en 401/403 o al parar la transferencia.

## 5. Adaptador MCP

- SDK: `github.com/modelcontextprotocol/go-sdk/mcp`. Herramientas tipadas con `mcp.AddTool(server, tool, handler)`;
  los JSON Schema de entrada/salida se infieren de structs Go con tags `json` y `jsonschema:"…"` (descripción), más
  restricciones explícitas (`minimum`, `maximum`, `pattern`, `enum`) en el `Tool.InputSchema` cuando la inferencia no
  basta.
- Pipeline como función envolvente `wrap[In, Out](name, fn)` que aplica, en orden:
  1. span `mcp.tool/<name>` y `invocation_id` (ULID) en `context`;
  2. allowlist (doble defensa: las deshabilitadas tampoco se registran);
  3. rate limit (`x/time/rate`, global + por herramienta);
  4. validación semántica (URNs, `path`, `params`, longitudes, CR/LF);
  5. guard de conexión;
  6. ejecución con `context.WithTimeout(tool.timeout)`;
  7. mapeo de error → `CallToolResult{IsError: true}` con `{code, message, retryable, hint}`;
  8. truncado a `max_result_bytes` (recorta arrays de mayor a menor y marca `truncated`);
  9. auditoría (store asíncrono), métricas y log.
- Transportes: `mcp.StdioTransport` o `mcp.NewStreamableHTTPHandler` montado en `server.http.addr` con middleware de
  auth de entrada (bearer estático de `server.http.auth.tokens` o validación JWT por JWKS), límite de cuerpo 1 MiB y
  `Origin` permitido configurable.
- `serverInfo`: `{name: "mcp-dsagent", version: <build>, schemaVersion}`; `instructions` breves que explican el orden
  típico: `list_providers` → `list_datasets` → `get_dataset_metadata` → `negotiate_access` → `start_transfer` →
  `query_data_service`.
- Sesiones: el `session_id` del transporte HTTP (o uno generado por proceso en stdio) y `clientInfo` se guardan en cada
  invocación.

## 6. Persistencia

### 6.1 Esquema (SQLite; Postgres usa `TIMESTAMPTZ`, `JSONB`, `BIGINT`)

```sql
CREATE TABLE invocations (
  id              TEXT PRIMARY KEY,          -- ULID
  session_id      TEXT NOT NULL,
  client_name     TEXT,
  client_version  TEXT,
  transport       TEXT NOT NULL,             -- stdio | http
  tool            TEXT NOT NULL,
  args_json       TEXT,                      -- saneado y recortado (<= 8 KiB)
  args_hash       TEXT NOT NULL,             -- sha256 de args canónicos, para agrupar repeticiones
  status          TEXT NOT NULL,             -- running | ok | error | rejected
  error_code      TEXT,
  error_message   TEXT,
  result_summary  TEXT,                      -- p.ej. "12 datasets", "state=FINALIZED"
  result_bytes    INTEGER,
  truncated       INTEGER NOT NULL DEFAULT 0,
  upstream_count  INTEGER NOT NULL DEFAULT 0,
  connector_state TEXT,                      -- estado al iniciar
  trace_id        TEXT,
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  duration_ms     INTEGER
);
CREATE INDEX idx_inv_started ON invocations(started_at);
CREATE INDEX idx_inv_tool_status ON invocations(tool, status);
CREATE INDEX idx_inv_session ON invocations(session_id);

CREATE TABLE upstream_calls (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  invocation_id  TEXT REFERENCES invocations(id) ON DELETE CASCADE,  -- NULL para sondas
  method         TEXT NOT NULL,
  route          TEXT NOT NULL,             -- plantilla, sin IDs ni query
  status_code    INTEGER,
  attempt        INTEGER NOT NULL DEFAULT 1,
  duration_ms    INTEGER NOT NULL,
  error          TEXT,
  at             TEXT NOT NULL
);
CREATE INDEX idx_up_inv ON upstream_calls(invocation_id);

CREATE TABLE operations (                   -- negociaciones y transferencias iniciadas por el MCP
  id              TEXT PRIMARY KEY,         -- id del ds-agent (negotiation o transfer process)
  kind            TEXT NOT NULL,            -- negotiation | transfer
  provider_did    TEXT NOT NULL,
  dataset_id      TEXT,
  offer_id        TEXT,
  agreement_id    TEXT,
  dataplane_id    TEXT,
  state           TEXT NOT NULL,
  state_reason    TEXT,
  invocation_id   TEXT,                     -- invocación que la creó
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  closed_at       TEXT
);
CREATE INDEX idx_op_lookup ON operations(kind, provider_did, dataset_id, state);
CREATE INDEX idx_op_agreement ON operations(agreement_id);

CREATE TABLE connector_probes (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  at            TEXT NOT NULL,
  state         TEXT NOT NULL,
  health_ok     INTEGER NOT NULL,
  auth_ok       INTEGER,
  latency_ms    INTEGER,
  circuits_json TEXT,
  dsp_versions  TEXT,
  participant   TEXT,
  error         TEXT
);
CREATE INDEX idx_probe_at ON connector_probes(at);

CREATE TABLE connector_state_transitions (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  at         TEXT NOT NULL,
  from_state TEXT NOT NULL,
  to_state   TEXT NOT NULL,
  cause      TEXT NOT NULL,                 -- probe | invocation | token | startup
  detail     TEXT
);
```

Sondas: se guarda una fila solo si cambia algo respecto a la anterior o cada `store.probe_sample` (def. 5 min), para
no llenar la BD cada 15 s.

### 6.2 Saneado de argumentos
- Claves con nombre sensible (`token`, `secret`, `password`, `authorization`) → `"[redacted]"`.
- Strings > 1 KiB recortados; total ≤ 8 KiB.
- `store.record_args: full | redacted | hash_only` (def. `redacted`).

### 6.3 Escritura
`store.Writer` recibe eventos por canal (buffer 1024) y escribe en batch cada 200 ms o 100 eventos. SQLite con
`journal_mode=WAL`, `busy_timeout=5000`, una sola conexión de escritura.

## 7. Configuración

### 7.1 Carga (Viper)
Prioridad: flags > entorno > `config.yaml` > defaults.

```go
v := viper.New()
setDefaults(v)                                // TODAS las claves, para que AutomaticEnv funcione con Unmarshal
v.SetConfigName("config"); v.SetConfigType("yaml")
v.AddConfigPath("."); v.AddConfigPath("$HOME/.config/mcp-dsagent"); v.AddConfigPath("/etc/mcp-dsagent")
if path := flagConfig; path != "" { v.SetConfigFile(path) }
v.SetEnvPrefix("MCPDS")
v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
v.AutomaticEnv()
_ = v.ReadInConfig()                          // fichero opcional
var cfg Config; v.Unmarshal(&cfg, viper.DecodeHook(mapstructure.StringToTimeDurationHookFunc()))
cfg.ResolveSecretFiles()                      // *_file → valor
cfg.Validate()
```

- Ejemplos de entorno: `MCPDS_CONNECTOR_BASE_URL`, `MCPDS_CONNECTOR_AUTH_MODE`, `MCPDS_CONNECTOR_AUTH_TOKEN`,
  `MCPDS_CONNECTOR_AUTH_OIDC_CLIENT_SECRET`, `MCPDS_SERVER_TRANSPORT`, `MCPDS_STORE_DSN`.
- Listas/mapas (peers) desde entorno: `MCPDS_CONNECTOR_PEERS` como JSON
  (`[{"alias":"provider-a","did":"did:web:…"}]`).
- `config print` vuelca la config efectiva con secretos enmascarados y el origen de cada clave.
- Sin recarga en caliente en v1 (los cambios de token llegan por OIDC o reinicio).

### 7.2 Fichero de ejemplo
Ver [`deploy/config.example.yaml`](../deploy/config.example.yaml).

## 8. Observabilidad

### 8.1 Logs
`log/slog` JSON a stderr (o fichero). Campos fijos: `service`, `version`, `invocation_id`, `session_id`, `tool`,
`trace_id`, `span_id`. Niveles: `debug` incluye rutas upstream; nunca cuerpos ni tokens. Puente opcional a OTLP logs
(`otelslog`) para Loki.

### 8.2 Trazas
- Raíz: `mcp.tool/<name>` (kind server). Atributos: `mcp.tool`, `mcp.session_id`, `mcp.client.name`,
  `mcpds.invocation_id`, `mcpds.connector.state`, `mcpds.result.truncated`, `error.type`.
- Hijos: `core.<op>` (p.ej. `core.wait_negotiation` con eventos por cada polling) y spans HTTP cliente de `otelhttp`
  con `http.route` plantilla y `server.address`.
- Propagación W3C hacia el ds-agent, que ya extrae `traceparent` (`ymir_boot` + `tracing-opentelemetry`): la traza
  cubre MCP → consumidor → proveedor → dataplane en el mismo Jaeger del stack de `ds-protocol`.
- Sondas en trazas propias `connector.probe`, muestreadas al 10 % salvo errores.
- Config estándar OTel por entorno (`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`).

### 8.3 Métricas
Instrumentos OTel; exportados por OTLP y/o Prometheus en `/metrics` del admin.

| Métrica | Tipo | Etiquetas |
|---|---|---|
| `mcpds_tool_invocations_total` | counter | `tool`, `status`, `error_code` |
| `mcpds_tool_duration_seconds` | histogram | `tool`, `status` |
| `mcpds_tool_result_bytes` | histogram | `tool` |
| `mcpds_tool_truncated_total` | counter | `tool` |
| `mcpds_rate_limited_total` | counter | `tool` |
| `mcpds_upstream_requests_total` | counter | `route`, `method`, `status_class` |
| `mcpds_upstream_duration_seconds` | histogram | `route`, `method` |
| `mcpds_connector_state` | gauge (1 en el estado actual) | `state` |
| `mcpds_connector_probe_latency_seconds` | histogram | — |
| `mcpds_connector_transitions_total` | counter | `from`, `to` |
| `mcpds_token_expiry_seconds` | gauge | — |
| `mcpds_operations_active` | gauge | `kind`, `state` |
| `mcpds_negotiation_wait_seconds` | histogram | `outcome` |
| `mcpds_store_write_errors_total` | counter | — |
| `mcpds_mcp_sessions_active` | gauge | `transport` |

Se entrega un dashboard Grafana (`deploy/grafana/mcp-dsagent.json`) que se suma al `agents.json` del stack de
`ds-protocol`.

### 8.4 Admin HTTP (`admin.addr`)

Con transporte `http` y `admin.addr` vacío (lo normal), estas rutas comparten el puerto de MCP junto a `/mcp`, como
una aplicación web de un solo puerto; entonces `admin.token` es obligatorio salvo `server.http.insecure`. Con `stdio`
escuchan en `127.0.0.1:9464`. Una dirección en `admin.addr` les da siempre un listener propio.

| Ruta | Descripción |
|---|---|
| `GET /healthz` | proceso vivo |
| `GET /readyz` | store accesible y conector no `DOWN` (configurable) |
| `GET /metrics` | Prometheus |
| `GET /admin/status` | estado de conexión + últimas transiciones |
| `GET /admin/invocations?tool=&status=&session=&since=&limit=` | auditoría |
| `GET /admin/invocations/{id}` | invocación + llamadas upstream |
| `GET /admin/operations?kind=&state=` | negociaciones/transferencias del MCP |
| `GET /admin/tools` | definiciones completas de las herramientas (esquemas y anotaciones) |
| `POST /admin/tools/{name}/call` | llama a una herramienta por la sesión MCP en memoria de la consola (auditada) |
| `GET /admin/info` | versión, transporte, versión de esquema y configuración efectiva enmascarada |
| `POST /admin/probe` | fuerza una sonda del conector |
| `GET /ui/` | consola web embebida (todo binario compilado tras `task gui`) |

Protegido con `admin.token` (bearer) salvo `healthz`/`readyz`/`metrics` si `admin.public_probes: true`.

### 8.5 Consola web (`gui/`)
Misma pila que la consola del ds-agent: React 18, TanStack Router (rutas por fichero) y Query, Tailwind 3 con el
preset de `@eunomia/ui` 0.3.0 (ymir). Se compila con `pnpm build:embed` en `internal/webui/dist` y el binario la
embebe siempre (`task build` compila antes la consola; la etapa `gui-builder` del Dockerfile hace lo mismo) y se sirve
en `/ui/` junto a la API admin. En desarrollo,
`task gui:dev` arranca Vite en `:5373` con proxy a `/admin`.

| Página | Contenido |
|---|---|
| Overview | estado del conector, invocaciones y errores de 24 h, operaciones abiertas, p50/p95 por herramienta |
| Invocations | auditoría filtrable; el detalle muestra argumentos saneados y llamadas al ds-agent, con «Run again» |
| Operations | negociaciones y transferencias iniciadas por el MCP |
| Tools | catálogo cerrado; cada herramienta tiene un playground que llama por `POST /admin/tools/{name}/call` |
| Connection | máquina de estados, circuit breakers, transiciones y sonda manual |
| Server | versión y configuración efectiva enmascarada |

El token admin se pide al entrar y vive solo en `sessionStorage`; si `admin.token` está vacío no se pide. Las
llamadas desde la consola se auditan como cliente `mcp-dsagent-console` y pasan por la misma validación y rate limit.
`@eunomia/ui` va empaquetado en `gui/vendor/` porque el tarball de la release `ui-v0.3.0` de ymir no está publicado.

## 9. Seguridad y gobierno

| Riesgo (paper §VII) | Medida |
|---|---|
| Herramientas demasiado permisivas | Lista cerrada, allowlist, sin modo `direct` ni `http+push`; `auto_contract` activo (decisión del usuario) pero solo con la primera oferta, sin contraofertas, y etiquetado `eunomia:agent: "mcp"`. |
| Prompt injection que lleva a exfiltración/SSRF | El LLM nunca aporta URLs: endpoints salen del ds-agent y se validan contra hosts permitidos; `path` y `params` saneados. |
| Fuga de credenciales | Tokens en tipo `secret`, redacción en logs/BD/respuestas, token de dataplane solo en memoria. |
| Aceptación de términos no deseados | Nunca se aceptan contraofertas; con varias ofertas se pide decisión explícita. |
| Abuso / bucles del agente | Rate limit, `wait_seconds` acotado, timeouts por herramienta, límite de tamaño de resultado. |
| Acceso no autenticado al MCP remoto | Auth de entrada obligatoria en HTTP (el arranque falla si `transport=http` sin tokens ni JWKS, salvo `insecure: true`). |
| Metadatos sensibles del catálogo | `include_raw_offers` desactivado; resúmenes por defecto. |
| Auditoría | Toda invocación queda registrada con traza; consultable por admin. |
| Identidad por invocación (SSI, trabajo futuro) | El pipeline tiene un hueco explícito `Authorizer` (no-op en v1) para validar credenciales por llamada. |

## 10. Pruebas

| Nivel | Qué | Cómo |
|---|---|---|
| Núcleo | casos de uso, máquina de estados, polling, filtrado/paginación, idempotencia | dobles a mano de `Connector`/`Store` y `Clock` falso |
| Adaptador ds-agent | mapeo de rutas, cabeceras, JSON-LD, errores, reintentos, breaker | `httptest.Server` con fixtures reales en `testdata/` |
| Store | migraciones, CRUD, purga | SQLite en memoria; Postgres con `testcontainers-go` (tag `integration`) |
| MCP | `tools/list`, esquemas golden, errores, truncado | cliente en memoria del SDK (`mcp.NewInMemoryTransports`) |
| Contrato | que las rutas usadas existen en el ds-agent | test que lee `ds-protocol/static/specs/openapi/merged_openapi.json` (excepto rutas RPC de transfers, ausentes del spec y cubiertas por E2E) |
| E2E | flujo del paper y flujo completo | `eval` contra `ds-protocol/examples/docker-compose.yaml` (tag `e2e`) |

## 11. Dependencias

| Necesidad | Librería |
|---|---|
| MCP | `github.com/modelcontextprotocol/go-sdk` |
| CLI / config | `spf13/cobra`, `spf13/viper` |
| SQLite / Postgres | `modernc.org/sqlite`, `jackc/pgx/v5` |
| Migraciones | `pressly/goose/v3` (SQL embebido) |
| OIDC | `golang.org/x/oauth2` (`clientcredentials`) |
| Observabilidad | `go.opentelemetry.io/otel` (+ `otlptracegrpc`, `otlpmetricgrpc`, `exporters/prometheus`, `contrib/.../otelhttp`), `log/slog` |
| Resiliencia | `sony/gobreaker/v2`, `golang.org/x/time/rate` |
| IDs | `oklog/ulid/v2` |
| Tests | `testing`, `httptest`, `testcontainers-go` |

## 12. Plan de entrega

| Hito | Contenido | Criterio de salida |
|---|---|---|
| H1 | Esqueleto: config Viper, telemetry, store SQLite + migraciones, MCP stdio, `connector_status` + prober | `connector_status` correcto contra ds-agent en modo `static` y con token erróneo (`UNAUTHORIZED`) |
| H2 | Descubrimiento: `list_providers`, `list_datasets`, `get_dataset_metadata` (peer y local), auditoría completa | Pasos 1-3 del paper con `eval` |
| H3 | Contratación y acceso: negociación, acuerdos, transferencia, dataplane, `stop_transfer` | Flujo completo hasta datos del mock vía proxy |
| H4 | HTTP transport + auth de entrada, OIDC, admin HTTP, métricas, dashboard | Traza única MCP→consumidor→proveedor visible en Jaeger |
| H5 | `auto_contract`, `allow_direct`, tests golden, contrato, E2E en CI, Docker | Evaluación reproducible con un comando |
