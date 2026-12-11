# 05 · Validación frente al paper

## 1. Correspondencia con el paper

| Paper | Prototipo TS | Este diseño |
|---|---|---|
| §IV.A Mediation server con conjunto fijo de herramientas | 3 herramientas | 11, lista cerrada con allowlist |
| §IV.B Interacción list → tools → invoke → HTTP → DCAT → result | sí | F1/F2 ([03-flujos.md](03-flujos.md)) |
| §V.B `list_datasets` con query/limit/offset | solo `catalog_id` | `query`, `keyword`, `limit`, `offset`, `next_offset` |
| Tabla Ib: `/catalogs/{id}/datasets`, `/datasets/{id}`, `/datasets/{id}/distributions` | rutas Rainbow antiguas | `source=local` con rutas `catalog-agent` actuales; `source=peer` vía RPC DSP |
| `query_data_service` → `GET {endpointURL}?params` | sí | `source=dataplane` (contrato real) y `direct` opcional para reproducir el paper |
| §III No replicar gobierno | — | RNF-02; nunca se aceptan contraofertas |
| §IV.B stdio como despliegue de desarrollo; SSE/HTTPS en producción | stdio | stdio + Streamable HTTP con auth |
| §VII allowlists, validación, saneado, auditoría | no | pipeline + store + admin |
| §VII SSI por invocación (futuro) | no | hueco `Authorizer` en el pipeline |
| §VIII esquemas como contrato versionado | no | `schema_version` + test golden |
| §VIII rate limiting, logging, auditoría | no | sí |
| §VI.A Cliente determinista y mock | TS | `eval/` y `mockdata/` en Go |

## 2. Entorno de evaluación

Base: `ds-protocol/examples/docker-compose.yaml` (proveedor :1200, consumidor :1100, backend mock :18080,
modo `static`, sin token). Se añade `deploy/docker-compose.yaml` con:
- `mockdata` (Go) en :8080: `GET /mock-data?product=&region=` → JSON con `records[]` y `received_filters`.
- Script de *seed* (`eval seed`) que, contra el **proveedor**, crea por API: dataset "MCP Evaluation Dataset",
  distribución con `accessService` apuntando al mock y una política ODRL `use` sin restricciones
  (`POST /api/v1/catalog-agent/dataset-offerings`).
- Onboarding consumidor→proveedor (`POST /api/v1/peer-connection/connect`) como paso previo, igual que
  `ds-protocol/examples/scripts/onboard.sh`.
- Stack de observabilidad de `ds-protocol` opcional para la evidencia de trazas.

## 3. Escenarios deterministas (`mcp-dsagent eval`)

El cliente lanza el servidor por stdio (o se conecta por HTTP), ejecuta pasos fijos y emite un informe JSON + resumen.

**E1 · Réplica del paper (`source=local`, `allow_direct`)** — MCP apuntando al proveedor.
1. `tools/list` contiene `list_datasets`, `get_dataset_metadata`, `query_data_service`.
2. `list_datasets {source:local}` → contiene "MCP Evaluation Dataset"; se elige el primero.
3. `get_dataset_metadata` → ≥ 1 `access_service.endpoint_url`; se elige el primero.
4. `query_data_service {data_service_id, params:{product:"example"}}` → JSON con `records`, `received_filters.product == "example"`.

**E2 · Flujo gobernado completo** — MCP apuntando al consumidor.
1. `connector_status` → `UP`.
2. `list_providers` → incluye `provider-a`.
3. `list_datasets {provider:"provider-a", query:"evaluation"}` → 1 resultado.
4. `get_dataset_metadata` → ≥ 1 oferta.
5. `negotiate_access` → `status=agreed`, `agreement_id`.
6. `start_transfer` → `state=STARTED`.
7. `query_data_service {transfer_id, params}` → JSON del backend vía proxy.
8. `stop_transfer` → `COMPLETED`.
9. Repetir 5 → reutiliza acuerdo (sin nueva negociación; verificable en `upstream_calls`).

**E3 · Gobierno y robustez**
- Herramienta deshabilitada no aparece en `tools/list`.
- `query_data_service` con `data_service_id` y `allow_direct:false` → `tool_disabled`/`invalid_argument`.
- `path: "../../admin"` → `invalid_argument` sin llamadas upstream.
- Token erróneo → `connector_status=UNAUTHORIZED`, herramientas fallan con `connector_unauthorized` en < 50 ms.
- Conector parado → `DOWN` tras `failures_to_down` sondas; al volver, `UP` y transición registrada.
- Ráfaga de 50 llamadas → `rate_limited` a partir del `burst`.
- Resultado grande → `truncated: true` y tamaño ≤ `max_result_bytes`.

**E4 · Cliente LLM real**
Claude Desktop/Code con `mcpServers` apuntando al binario; tarea en lenguaje natural ("¿qué datos de evaluación ofrece
provider-a? consigue acceso y enséñame los registros de product=example"). Se valida con la auditoría que la secuencia
de herramientas coincide con E2.

## 4. Criterios de éxito (amplían §VI.B del paper)
1. Todas las interacciones MCP completan sin errores de protocolo.
2. Cada respuesta es coherente con las entidades del ds-agent (IDs verificados por API admin).
3. Los datos llegan **a través del dataplane** con contrato y transferencia reales (E2).
4. Cada invocación tiene fila en `invocations`, sus `upstream_calls` y una traza que enlaza con los spans del ds-agent.
5. Las salvaguardas de E3 se comportan como se espera.

## 5. Métricas a reportar
- Latencia por herramienta (p50/p95) y sobrecarga del MCP (duración total − suma upstream).
- Nº de llamadas upstream por herramienta (coste de abstracción).
- Tamaño de resultado antes/después de truncar (efecto sobre contexto).
- Tiempo hasta `agreed` y hasta `STARTED`.

## 6. Ejecución

```bash
task test           # unitarios + conformidad con -race
task conformance    # solo conformance/ (TestT_<REQ>), contra un ds-agent falso con estado
task trace          # regenera TRACEABILITY.md (requisito → test)
task eval:fake      # eval de 8 pasos contra deploy/fake-dsagent
bin/mcp-dsagent eval --provider-autopilot http://127.0.0.1:1200   # contra dev:consumer + dev:provider
```

## 7. Resultados (2026-12-11)
- Conformidad: 46/46 requisitos con test (`TRACEABILITY.md`); `go test -race ./...` en verde; cobertura del núcleo ≥ 80 %.
- E2E real (dev:consumer 1100, dev:provider 1200 con autopilot): los 8 pasos de `eval` pasan; una consulta en frío
  (negociación + transferencia + lectura) tarda ~2,3 s; procesos etiquetados `{"eunomia:agent":"mcp"}`; ni la base de
  datos, ni el WAL, ni los logs, ni el informe contienen el token de pull.
- Validación exploratoria con un agente Claude como cliente MCP. Hallazgos corregidos, cada uno con test de regresión:
  - traversal codificado (`%2e%2e`, `%2F%2F`) aceptado; ahora se valida el path descodificado;
  - 403 del proxy tratado como `transfer_suspended` con la transferencia `STARTED`; ahora es `data_service_error`;
  - `retryable` engañoso: el 404 del proveedor y leer una transferencia cerrada ya no son reintentables;
  - `stop_transfer` no idempotente;
  - `transfer_id` caducado con `dataset_id` daba error; ahora obtiene otra transferencia;
  - un fallo perdía el progreso; ahora `error.details` lleva los ids y los pasos;
  - historial de negociación con fechas a cero y en orden inverso; ahora usa `occurredAt`, cronológico, con la transición;
  - sin límite de filas; ahora existe `max_rows`;
  - `list_datasets` no decía qué se puede leer; ahora tiene `readable_distributions`.

  Esquema de herramientas: 1.3.0.
- Hallazgos que dependen del ds-agent:
  - `rpc/setup-request` no admite distribución (ver `02-herramientas.md` §10);
  - las RPC de transferencia faltan en `merged_openapi.json` y solo están en `fe-gateway.yaml` (el test de contrato
    carga ambos).
