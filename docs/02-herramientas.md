# 02 · Catálogo cerrado de herramientas

Principio: cada herramienta corresponde a una **intención del LLM**, no a un endpoint. La herramienta encapsula la
secuencia de llamadas, los formatos JSON-LD, las cabeceras de auth y las esperas; el LLM solo ve un esquema pequeño y
estable. Nada se genera dinámicamente desde el OpenAPI (paper §II).

Convenciones
- `provider`: alias de `connector.peers` o DID (`did:web:…`). Se resuelve a `{did, dsp_address}`.
- IDs del ds-agent: URNs (`urn:…`). Se validan con `^urn:[a-z0-9][a-z0-9-]{0,31}:[^\s]+$`.
- Rutas relativas a `connector.base_url` (consumidor). `API` = `/api/v1`. `DSP` = `/dsp/current`.
- Cuerpos RPC con `@context: https://w3id.org/eunomia/v1/context.jsonld` y `@type: Rpc…`.
- Toda salida incluye `meta: {invocation_id, trace_id, truncated}`.

## Resumen

| # | Herramienta | Grupo | Lectura | Llamadas al ds-agent |
|---|---|---|---|---|
| 1 | `connector_status` | Estado | sí | ninguna (estado cacheado del prober); `refresh:true` fuerza sonda |
| 2 | `list_providers` | Descubrimiento | sí | `GET API/mates` + peers de config |
| 3 | `list_datasets` | Descubrimiento | sí | `POST DSP/catalog/rpc/setup-catalog-request` · local: `GET API/catalog-agent/datasets` |
| 4 | `get_dataset_metadata` | Descubrimiento | sí | `POST DSP/catalog/rpc/setup-dataset-request` · local: `GET …/datasets/{id}`, `…/distributions/dataset/{id}`, `…/data-services/{id}`, `…/odrl-policies?entity=` |
| 5 | `negotiate_access` | Contratación | no | `POST DSP/negotiations/rpc/setup-request-init`, polling `GET API/negotiation-agent/negotiation-processes/{id}`, `rpc/setup-verification`, `GET …/agreements/process/{id}` |
| 6 | `get_negotiation` | Contratación | sí | `GET …/negotiation-processes/{id}`, `…/offers/process/{id}/last`, `…/agreements/process/{id}` |
| 7 | `list_agreements` | Contratación | sí | `GET API/negotiation-agent/agreements?…` |
| 8 | `start_transfer` | Acceso | no | `POST DSP/transfers/rpc/setup-request` (`autoStart:true`), polling `GET API/transfer-agent/transfer-processes/{id}` |
| 9 | `get_transfer` | Acceso | sí | `GET …/transfer-processes/{id}`, `GET API/transfer-agent/dataplane/dataplane-processes/transfer-process/{id}` |
| 10 | `query_data_service` | Acceso | sí* | `GET …/dataplane-processes/transfer-process/{id}`, `GET …/{dpId}/info`, `GET /dataplane/proxy/{dpId}/{path}?params` |
| 11 | `stop_transfer` | Acceso | no | `POST DSP/transfers/rpc/setup-completion` o `rpc/setup-termination` |

\* `query_data_service` es de lectura sobre los datos, pero puede crear contratos si `auto_contract` está activo.

---

## 1. `connector_status`
Estado de la conexión con el ds-agent. Úsala antes de diagnosticar fallos.

- Entrada: `{ refresh?: bool }`
- Salida: `{ state: UP|DEGRADED|UNAUTHORIZED|DOWN|UNKNOWN, base_url, auth_mode, participant: {id, nick}, dsp_versions: [..], circuits: [{host, state}], token_expires_in_s?, last_probe_at, last_ok_at, consecutive_failures, last_error? }`
- Anotaciones: `readOnly`, `idempotent`.

## 2. `list_providers`
Proveedores con los que el conector puede hablar (onboarding hecho) más los alias de config.

- Entrada: `{ query?: string }`
- Salida: `{ providers: [{alias?, did, nick?, dsp_address?, source: config|mates|both}] }`
- Mapeo: `GET API/mates` (participantes conocidos) ∪ `connector.peers`. Si un alias de config no aparece en mates se
  marca `onboarded: false`: la llamada de catálogo fallará porque falta el token GNAP.

## 3. `list_datasets` (paper)
Busca datasets en el catálogo de un proveedor. Paginado para no saturar el contexto.

- Entrada: `{ provider?: string, source?: "peer"|"local" = "peer", query?: string, keyword?: string, limit?: 1..50 = 20, offset?: int = 0, no_cache?: bool }`
  - `source=local` lista el catálogo del propio ds-agent (modo exacto del paper contra un proveedor).
  - Sin `provider` y con un solo peer configurado, se usa ese.
- Salida: `{ provider, total, offset, limit, datasets: [{id, title, description, keywords[], themes[], offers_count, has_distributions}], next_offset? }`
- Mapeo peer: `POST DSP/catalog/rpc/setup-catalog-request` con
  `{"@type":"RpcCatalogRequestMessage","associatedAgentPeer":<did>,"noCache":<no_cache>}` → `response.dataset[]`.
  El catálogo completo se cachea `catalog_cache_ttl` (def. 60 s) por proveedor; filtrado y paginación en el MCP (el RPC
  no pagina).
- Mapeo local: `GET API/catalog-agent/datasets?limit=&cursor=` (JSON-LD `@graph`, `x-total-count`, `x-next-cursor`).
  `offset` se traduce a cursor recorriendo páginas y cacheando cursores.
- Filtro: `query` sobre título/descripción (case-insensitive, sin acentos); `keyword` exacto sobre `dcat:keyword`.

## 4. `get_dataset_metadata` (paper)
Detalle de un dataset: distribuciones, servicios de datos y ofertas ODRL negociables.

- Entrada: `{ dataset_id: urn, provider?: string, source?: "peer"|"local" }`
- Salida: `{ id, title, description, keywords[], issued?, modified?, creator?, offers: [{offer_id, actions[], constraints_summary, raw?}], distributions: [{id, title?, format?, access_service: {id, title?, endpoint_url?, endpoint_description?}}], contract_status: {agreement_id?, transfer_id?} }`
  - `contract_status` se rellena desde el almacén local de operaciones (acuerdos/transferencias ya obtenidos para ese
    dataset y proveedor) para que el LLM no renegocie.
  - `raw` (oferta ODRL completa) solo si `include_raw_offers: true` en config; por defecto resumen legible.
- Mapeo peer: `POST DSP/catalog/rpc/setup-dataset-request` `{"@type":"RpcDatasetRequestMessage","associatedAgentPeer","dataset"}`.
- Mapeo local: tabla 1b del paper actualizada (`/datasets/{id}`, `/distributions/dataset/{id}`, `accessService` →
  `/data-services/{id}`, `/odrl-policies?entity={id}`).

## 5. `negotiate_access`
Pide acceso a un dataset aceptando una de sus ofertas. No negocia términos: propone la oferta tal cual.

- Entrada: `{ provider: string, dataset_id: urn, offer_id: urn, wait_seconds?: 0..120 = 30 }`
- Salida: `{ negotiation_id, state, agreement_id?, status: "agreed"|"pending"|"needs_decision"|"terminated", counter_offer?, reason? }`
- Anotaciones: `destructive: false`, `idempotent: true` (por clave `provider+dataset+offer`: si existe un acuerdo vigente
  o una negociación en curso se devuelve esa).
- Mapeo:
  1. `POST DSP/negotiations/rpc/setup-request-init` con `{"@type":"RpcNegotiationRequestInitMessage","associatedAgentPeer":<did>,"providerAddress":<dsp_address>,"offer":{"@id":<offer_id>,"@type":"Offer","target":<dataset_id>,"permission":[...]}}`.
     La `permission` se copia de la oferta del catálogo (se relee con `setup-dataset-request`), no la inventa el LLM.
  2. Polling `GET API/negotiation-agent/negotiation-processes/{id}` con backoff hasta estado estable o `wait_seconds`.
  3. `AGREED` + `negotiation.auto_verify: true` → `POST rpc/setup-verification {"@id"}` (acuse de protocolo DSP,
     sin decisión de política).
  4. `FINALIZED` → `GET …/agreements/process/{id}` → `items[0].id`.
  5. `OFFERED` (contraoferta) → `needs_decision` con la oferta. **No** se acepta automáticamente.

## 6. `get_negotiation`
- Entrada: `{ negotiation_id: urn }`
- Salida: misma forma que `negotiate_access` más `history: [{state, at}]` (de `negotiation-messages/process/{id}`).

## 7. `list_agreements`
- Entrada: `{ provider?: string, dataset_id?: urn, limit?: 1..50 = 20, cursor?: string }`
- Salida: `{ agreements: [{agreement_id, dataset_id, provider_did, state, created_at, negotiation_id}], next_cursor? }`
- Mapeo: `GET API/negotiation-agent/agreements?target=&providerId=&limit=&cursor=`.

## 8. `start_transfer`
Abre una transferencia `http+pull` sobre un acuerdo.

- Entrada: `{ agreement_id: urn, provider?: string, wait_seconds?: 0..60 = 20 }`
- Salida: `{ transfer_id, state, ready: bool, status: "started"|"pending"|"terminated", reason? }`
- Idempotente: si hay una transferencia `STARTED` del MCP para ese acuerdo, se reutiliza.
- Mapeo: `POST DSP/transfers/rpc/setup-request` con
  `{"@type":"RpcTransferRequestMessage","associatedAgentPeer","agreementId","format":"http+pull","providerAddress","autoStart":true}`
  → `transferAgentModel.id`; polling `GET API/transfer-agent/transfer-processes/{id}` hasta `STARTED`.
  Fallback (`transfer.use_bff_rpc: true`): `POST DSP/transfers/bff-rpc/setup-request`.
- El formato `http+push` queda fuera: requiere un endpoint receptor que el LLM no controla.

## 9. `get_transfer`
- Entrada: `{ transfer_id: urn }`
- Salida: `{ transfer_id, state, agreement_id, provider_did, dataplane: {id, state, interaction_mode, ready}, state_reason? }`
  (sin token ni `ingress_url` interna).

## 10. `query_data_service` (paper)
Lee datos de un dataset a través del dataplane; si hace falta, negocia y transfiere antes (`auto_contract`, def. `true`).

- Entrada:
  - `{ transfer_id: urn, path?, params?, max_rows? }`: lee por una transferencia `STARTED`.
  - `{ provider?, dataset_id: urn, distribution_id?, path?, params?, max_rows?, wait_seconds? }`: reutiliza una
    transferencia `STARTED` del almacén o encadena negociación (primera oferta, sin contraofertas, etiquetada
    `eunomia:agent: "mcp"`) y `rpc/setup-request` con `autoStart`.
  - Con ambos, `transfer_id` manda mientras siga `STARTED`; si ya terminó, se usa `dataset_id` para obtener otra.
- Salida: `{ status: ok|pending|choose_distribution|data_service_error, transfer_id, agreement_id, negotiation_id,
  http_status, content_type, row_count, rows_returned?, bytes, data|text, distributions?, steps, reason? }`.
  - `choose_distribution`: el dataset tiene varias distribuciones `http+pull`; se repite con `distribution_id`.
  - `data_service_error`: contrato y transferencia bien, pero el servicio del proveedor respondió no-2xx (también un 403 del
    proxy con la transferencia `STARTED`).
  - `max_rows` (1–1000) recorta la lista de filas (`records`, `items`, `data`…); `row_count` conserva el total.
- Errores: llevan `error.details` con `negotiation_id`, `agreement_id`, `transfer_id` y `steps` ya obtenidos, para
  reanudar en vez de repetir. Leer una transferencia `COMPLETED`/`TERMINATED` da `transfer_suspended` con
  `retryable: false` y la pista de repetir con `dataset_id`.
- Mapeo:
  1. `GET API/transfer-agent/dataplane/dataplane-processes/transfer-process/{transfer_id}` → `id` y token de pull
     (solo en memoria; nunca llega al LLM, a logs ni a la base de datos).
  2. `GET …/dataplane-processes/{dpId}/info` → `ingress_url`.
  3. `GET {ingress_url}/{path}?params` con `Authorization: Bearer <token>`.
  - `path`: se quitan las `/` iniciales; se comprueba también descodificado (hasta 3 niveles de `%xx`), así que
    `%2e%2e`, `%2F%2F` o `%252e` se rechazan; `params`: claves `[A-Za-z0-9_.-[]]{1,64}`, valores ≤ 512 chars.
  - `ingress_url` debe compartir host con `connector.base_url` o estar en `connector.dataplane_allowed_hosts` (SSRF).
- Limitación del ds-agent: el cuerpo de `rpc/setup-request` no lleva distribución; el proveedor elige por formato
  (`get_distribution_by_format`). Si dos distribuciones comparten formato, `distribution_id` no puede imponerse, y si
  la elegida no tiene conector el proveedor responde 404 (`not_found`, no reintentable).

**Visualización (RF-50, RF-51).** Si el proveedor publica `eunomia:visualization` en el dataset o la distribución,
o la configuración tiene una regla en `tools.visualizations`, la respuesta incluye `visualization` (`chart`, `x`,
`y`, `unit`, `title`, `columns`, `labels`, `rows`, `source`). La herramienta lleva `_meta.ui.resourceUri =
ui://mcp-dsagent/data-view`: los clientes con MCP Apps pintan el resultado como tabla y gráfico, y desde la vista
pueden cargar todas las filas, cerrar la transferencia o elegir distribución.

## 11. `stop_transfer`
Idempotente: sobre una transferencia ya `COMPLETED`/`TERMINATED` devuelve su estado sin llamar al ds-agent.

- Entrada: `{ transfer_id: urn, mode?: "complete"|"terminate" = "complete", reason?: string }`
- Salida: `{ transfer_id, state }`
- Anotaciones: `destructive: true`.
- Mapeo: `POST DSP/transfers/rpc/setup-completion {"@id"}` o `rpc/setup-termination {"@id","code","reason":[..]}`.

---

## Recursos MCP

| URI | Contenido |
|---|---|
| `dsagent://status` | Igual que `connector_status`. Notifica `resources/updated` en cada transición si el cliente se suscribe. |
| `dsagent://invocations/recent` | Últimas 50 invocaciones de la sesión actual (resumen, sin argumentos). |

## Errores normalizados

| `code` | Origen | `retryable` |
|---|---|---|
| `invalid_argument` | validación de entrada | no |
| `tool_disabled` | allowlist | no |
| `rate_limited` | gobierno | sí |
| `connector_unavailable` | prober `DOWN`, circuito abierto, timeout | sí |
| `connector_unauthorized` | 401/403 de OAuth del ds-agent | no |
| `provider_unknown` | alias/DID no resoluble | no |
| `provider_not_onboarded` | error GNAP en RPC de catálogo | no |
| `not_found` | 404 del ds-agent | no |
| `policy_rejected` | negociación `TERMINATED` por el proveedor | no |
| `needs_decision` | contraoferta | no |
| `transfer_not_ready` / `transfer_suspended` | dataplane 401/403 | sí |
| `upstream_error` | resto (incluye cuerpo `{message, error_code, reasons}` o error DSP `{code, reason[]}` resumido) | según estado |

## Versionado de esquemas
`tools.schema_version` (semver) se publica en `serverInfo` y en la descripción de cada herramienta. Un test golden
serializa todos los esquemas; cambiarlos sin subir versión rompe la build (paper §VIII).
