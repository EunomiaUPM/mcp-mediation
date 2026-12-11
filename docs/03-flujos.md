# 03 · Flujos

Participantes: **C** cliente MCP/LLM · **M** servidor MCP (este proyecto) · **A** ds-agent consumidor · **P** ds-agent
proveedor · **B** backend de datos · **S** almacén (SQLite/Postgres). Todas las flechas M→A llevan el token de usuario y
`traceparent`.

## F0 · Arranque

```mermaid
sequenceDiagram
    participant M as MCP server
    participant S as Store
    participant A as ds-agent
    M->>M: Viper: defaults → config.yaml → env MCPDS_* → flags
    M->>M: validar config (URLs, modo auth, peers, tools)
    M->>M: telemetry: slog, OTel tracer/meter (OTLP opcional)
    M->>S: abrir + migraciones (goose, embebidas)
    M->>M: TokenSource (none | static | oidc)
    M->>A: sonda inicial (health, dspace-version, mates/myself)
    A-->>M: estado → UP / DEGRADED / UNAUTHORIZED / DOWN
    M->>S: connector_state_transitions (UNKNOWN → X)
    M->>M: registrar herramientas habilitadas (allowlist)
    M->>M: arrancar workers: prober, purga, (admin HTTP)
    M->>M: arrancar transporte MCP (stdio | streamable HTTP)
```

- Si la sonda inicial falla, el servidor **arranca igualmente** (estado `DOWN`) para que el LLM pueda llamar a
  `connector_status` y explicar el problema. `startup.require_connector: true` cambia esto a fallo duro.
- Con stdio, logs solo a stderr o fichero.

## F1 · Ciclo de una invocación (genérico)

```mermaid
sequenceDiagram
    participant C as Cliente MCP
    participant M as MCP adapter
    participant G as Pipeline (middleware)
    participant U as Caso de uso
    participant A as ds-agent
    participant S as Store
    C->>M: tools/call {name, arguments}
    M->>G: span "tool <name>", invocation_id
    G->>G: allowlist → rate limit → validar args
    G->>G: guard de conexión (DOWN/UNAUTHORIZED → fallo rápido)
    G->>S: insert invocation (status=running, args saneados)
    G->>U: ejecutar
    U->>A: 1..n llamadas HTTP (span hijo cada una)
    A-->>U: respuestas
    U-->>G: resultado de dominio | error tipado
    G->>G: mapear error, truncar a max_result_bytes
    G->>S: update invocation (status, duración, tamaños) + upstream_calls
    G->>G: métricas y log
    G-->>M: CallToolResult (structuredContent + text, isError?)
    M-->>C: respuesta JSON-RPC
```

La escritura en el almacén es asíncrona (canal con buffer y batch); si el almacén falla, la invocación no falla: se
incrementa `mcpds_store_write_errors_total` y se loguea.

## F2 · Validación del paper (descubrimiento → metadatos → consulta)

```mermaid
sequenceDiagram
    participant C as Cliente
    participant M as MCP
    participant A as ds-agent consumidor
    participant P as ds-agent proveedor
    C->>M: tools/list
    M-->>C: 11 herramientas (o las habilitadas)
    C->>M: list_datasets {provider:"provider-a", limit:5}
    M->>A: POST /dsp/current/catalog/rpc/setup-catalog-request
    A->>P: DSP CatalogRequestMessage (token GNAP)
    P-->>A: dcat:Catalog
    A-->>M: RpcCatalogResult
    M->>M: cachear, filtrar, paginar, resumir
    M-->>C: {datasets:[...], total, next_offset}
    C->>M: get_dataset_metadata {dataset_id}
    M->>A: POST .../rpc/setup-dataset-request
    A->>P: DSP dataset request
    P-->>A: dcat:Dataset (+ hasPolicy, distribution)
    A-->>M: RpcCatalogResult
    M-->>C: {offers:[...], distributions:[...], contract_status}
```

Modo `source=local` (réplica literal del paper, M apuntando al proveedor): `GET /api/v1/catalog-agent/datasets`,
`/datasets/{id}`, `/distributions/dataset/{id}`, `/data-services/{id}`.

## F3 · Negociación (`negotiate_access`)

```mermaid
sequenceDiagram
    participant C as Cliente
    participant M as MCP
    participant S as Store
    participant A as ds-agent consumidor
    participant P as ds-agent proveedor
    C->>M: negotiate_access {provider, dataset_id, offer_id}
    M->>S: ¿operación previa para (provider, dataset, offer)?
    alt acuerdo vigente
        S-->>M: agreement_id
        M-->>C: status=agreed (reutilizado)
    else nueva
        M->>A: POST .../rpc/setup-dataset-request (releer oferta exacta)
        M->>A: POST /dsp/current/negotiations/rpc/setup-request-init
        A->>P: ContractRequestMessage
        A-->>M: negotiationAgentModel {id, state: REQUESTED}
        M->>S: operation(kind=negotiation, id, state)
        loop hasta estado estable o wait_seconds
            M->>A: GET /api/v1/negotiation-agent/negotiation-processes/{id}
        end
        alt AGREED y auto_verify
            M->>A: POST .../rpc/setup-verification {"@id"}
            A->>P: ContractAgreementVerificationMessage
            M->>A: GET negotiation-processes/{id} (→ FINALIZED)
        end
        alt FINALIZED
            M->>A: GET /api/v1/negotiation-agent/agreements/process/{id}
            M->>S: operation.agreement_id
            M-->>C: status=agreed, agreement_id
        else OFFERED (contraoferta)
            M->>A: GET .../offers/process/{id}/last
            M-->>C: status=needs_decision, counter_offer
        else TERMINATED
            M-->>C: isError policy_rejected + reason
        else timeout
            M-->>C: status=pending, negotiation_id (seguir con get_negotiation)
        end
    end
```

Estados estables para el polling: `OFFERED`, `AGREED` (si no hay auto_verify), `FINALIZED`, `TERMINATED`. Backoff
250 ms → 2 s, jitter 20 %.

## F4 · Transferencia y lectura de datos (`start_transfer` + `query_data_service`)

```mermaid
sequenceDiagram
    participant C as Cliente
    participant M as MCP
    participant A as ds-agent consumidor
    participant P as ds-agent proveedor
    participant B as Backend
    C->>M: start_transfer {agreement_id}
    M->>A: POST /dsp/current/transfers/rpc/setup-request (http+pull, autoStart)
    A->>P: TransferRequestMessage
    P-->>A: TransferStartMessage (worker del proveedor)
    A-->>M: transferAgentModel {id, state}
    loop hasta STARTED o wait_seconds
        M->>A: GET /api/v1/transfer-agent/transfer-processes/{id}
    end
    M-->>C: {transfer_id, state: STARTED, ready: true}
    C->>M: query_data_service {transfer_id, params}
    M->>A: GET .../dataplane/dataplane-processes/transfer-process/{id}
    A-->>M: {id: dpId, ingressConfig.HttpListener.token}
    M->>A: GET .../dataplane-processes/{dpId}/info
    A-->>M: {ingress_url}
    M->>M: validar host de ingress_url, token → caché en memoria
    M->>A: GET /dataplane/proxy/{dpId}/{path}?params  (Bearer token)
    A->>P: proxy dataplane
    P->>B: petición con credenciales del backend
    B-->>P: datos
    P-->>A: datos
    A-->>M: 200 + body
    M->>M: parsear JSON, contar filas, truncar
    M-->>C: {data, row_count, truncated}
```

## F5 · Petición compuesta (`query_data_service` con `dataset_id` y `auto_contract`)

```mermaid
flowchart TD
    Q[query_data_service provider+dataset_id] --> T{¿transferencia STARTED en Store?}
    T -- sí --> R[leer vía dataplane F4]
    T -- no --> AG{¿acuerdo vigente en Store o en list_agreements?}
    AG -- sí --> ST[start_transfer F4] --> R
    AG -- no --> AC{auto_contract?}
    AC -- no --> E1[error needs_contract + offers del dataset]
    AC -- sí --> MD[get_dataset_metadata] --> O{¿una sola oferta?}
    O -- no --> E2[error needs_decision + lista de ofertas]
    O -- sí --> N[negotiate_access F3] --> NS{agreed?}
    NS -- no --> E3[devolver estado pending/needs_decision]
    NS -- sí --> ST
```

Con varias ofertas nunca se elige por el LLM: se devuelve la lista y se le pide una decisión explícita.

## F6 · Sonda y máquina de estados de conexión

```mermaid
stateDiagram-v2
    [*] --> UNKNOWN
    UNKNOWN --> UP: health OK + auth OK
    UNKNOWN --> DOWN: health falla
    UNKNOWN --> UNAUTHORIZED: health OK + 401/403
    UP --> DEGRADED: circuits degraded / latencia > umbral / dspace-version falla
    DEGRADED --> UP: todo OK
    UP --> DOWN: N fallos consecutivos
    DEGRADED --> DOWN: N fallos consecutivos
    DOWN --> UP: health OK + auth OK
    UP --> UNAUTHORIZED: 401/403 en sonda o en invocación
    UNAUTHORIZED --> UP: token renovado + auth OK
```

Sonda cada `connector.probe.interval` (def. 15 s; 5 s mientras `DOWN`):
1. `GET /health` (texto `OK`).
2. `GET /health/circuits` → `{status, circuits[]}`; `degraded` ⇒ `DEGRADED`.
3. `GET /.well-known/dspace-version` → versiones DSP (se guardan; cambio ⇒ evento).
4. `GET /api/v1/mates/myself` con token → valida auth e identidad del participante.

Las invocaciones también alimentan el estado (un 401 real ⇒ `UNAUTHORIZED` inmediato; un timeout cuenta como fallo).
Cada transición: fila en `connector_state_transitions`, log `warn`, métrica, y notificación `resources/updated` de
`dsagent://status`.

## F7 · Token OIDC

```mermaid
sequenceDiagram
    participant M as TokenSource oidc
    participant K as Keycloak
    M->>K: POST /realms/{r}/protocol/openid-connect/token (client_credentials | password)
    K-->>M: access_token (exp), refresh_token?
    M->>M: programar refresco a exp - refresh_skew (def. 30 s)
    Note over M: 401 del ds-agent ⇒ invalidar y reintentar una vez con token nuevo
```

Métrica `mcpds_token_expiry_seconds`. Error de obtención ⇒ estado `UNAUTHORIZED` con causa.

## F8 · Purga y apagado

- Purga cada hora: borra `invocations`/`upstream_calls` más antiguas que `store.retention.invocations_days`, y
  transiciones según `store.retention.state_days`. Las `operations` activas no se purgan.
- SIGINT/SIGTERM (o EOF en stdin con stdio): dejar de aceptar llamadas, esperar las activas hasta `shutdown_timeout`,
  vaciar el buffer de escritura del almacén, flush de OTel, cerrar BD.
