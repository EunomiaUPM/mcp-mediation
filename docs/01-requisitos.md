# 01 · Requisitos

Capa de mediación MCP sobre la API del **ds-agent** de Eunomia (repo `ds-protocol`), reescrita en Go a partir del prototipo
[`jaimealruiz/mcp-dsp`](https://github.com/jaimealruiz/mcp-dsp). Sirve como implementación de validación del paper
*"Bridging LLM Agents and Data Spaces: An Architectural Mediation Approach using the Model Context Protocol"* (arXiv 2609.30341).

## 1. Contexto y punto de partida

| | Prototipo `mcp-dsp` (TS) | Este proyecto (Go) |
|---|---|---|
| Herramientas | 3 (`list_datasets`, `get_dataset_metadata`, `query_data_service`) | Lista cerrada de 11, agrupadas en descubrimiento, contratación, acceso y estado |
| API destino | Rutas antiguas de Rainbow (`/api/v1/catalogs`, `/api/v1/datasets/{id}`…) que **ya no existen** en el ds-agent | Rutas actuales: `/api/v1/catalog-agent/*`, `/dsp/current/{catalog,negotiations,transfers}/rpc/*`, dataplane proxy |
| Acceso a datos | `GET endpointURL?filtros` directo, saltándose contrato y transferencia | Negociación → acuerdo → transferencia `http+pull` → proxy del dataplane del consumidor con token de capacidad |
| Auth hacia el conector | Ninguna | Token estático o OIDC (Keycloak) con refresco, cabecera configurable |
| Transporte MCP | stdio | stdio y Streamable HTTP |
| Persistencia | Ninguna | Registro de invocaciones, llamadas upstream, operaciones en curso y estado de conexión |
| Observabilidad | `console.error` | slog JSON, trazas y métricas OpenTelemetry, `/metrics`, health |
| Configuración | 1 variable de entorno | `config.yaml` + variables de entorno vía Viper |

El paper deja explícitamente como trabajo futuro: contratación, transferencia, dataplane, autenticación, auditoría,
rate limiting y allowlists (secciones V, VII, VIII). Este proyecto los cubre **sin replicar la lógica de gobierno del
conector**: toda decisión de identidad, política y contrato sigue siendo autoritativa en el ds-agent (paper §III).

## 2. Alcance

**Dentro**
- Servidor MCP con una lista **cerrada** de herramientas (no se generan a partir del OpenAPI; paper §II).
- Rol principal: el MCP habla con el ds-agent **consumidor** (el que tiene usuario/token del operador) y, a través de
  él, con catálogos de proveedores remotos. Rol secundario: lectura del catálogo **local** (modo del paper, contra un
  proveedor).
- Orquestación de llamadas a la API (secuenciar RPCs, esperar estados) para que una herramienta resuelva una intención
  completa del LLM.
- Persistencia de auditoría y de estado de conexión.
- Cliente de evaluación determinista y servicio de datos mock, reescritos en Go.

**Fuera**
- Gestión del catálogo (crear datasets, políticas, plantillas), onboarding GNAP/SSI, keystore, wallet.
- Decidir políticas ODRL o aceptar contraofertas con lógica propia: se devuelven al LLM/operador.
- Lado proveedor de la negociación (lo resuelve el ds-agent proveedor).
- Modificar el ds-agent. Todo va por su API HTTP pública/admin.

## 3. Actores

| Actor | Descripción |
|---|---|
| Cliente MCP / LLM | Claude Desktop, Claude Code, un agente o el cliente de evaluación. Descubre e invoca herramientas. |
| Operador | Configura el servidor (`config.yaml`/env), consulta auditoría y estado. |
| ds-agent consumidor | Conector Eunomia al que se conecta el MCP. Autentica al usuario (OAuth/Keycloak o modo `static`). |
| ds-agent proveedor | Peer remoto. El MCP no le habla directamente salvo en modo `local` (catálogo propio). |
| Backend de datos | Servicio detrás del dataplane del proveedor (en evaluación, el mock). |
| Stack de observabilidad | OTel Collector, Jaeger, Prometheus, Loki, Grafana (`ds-protocol/deployment/dev/docker-compose.observability.yaml`). |

## 4. Requisitos funcionales

### Protocolo MCP
- **RF-01** Implementar MCP (JSON-RPC 2.0) con el SDK oficial de Go: `initialize`, `tools/list`, `tools/call`,
  `resources/list`, `resources/read`.
- **RF-02** Transportes: `stdio` (paper, desarrollo) y Streamable HTTP (despliegue remoto/sidecar), seleccionables por
  configuración. Con stdio, nada que no sea JSON-RPC sale por stdout.
- **RF-03** Cada herramienta publica `inputSchema` y `outputSchema` JSON Schema, título, descripción orientada al LLM y
  anotaciones (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`).
- **RF-04** El resultado de cada herramienta se devuelve como `structuredContent` y además como bloque `text` JSON
  (compatibilidad con clientes antiguos y con el cliente de evaluación del paper).
- **RF-05** Los errores de negocio se devuelven como resultado con `isError: true` y un objeto
  `{code, message, retryable, hint}`; los errores de protocolo (args inválidos, herramienta desconocida) como error
  JSON-RPC.

### Herramientas (detalle en [02-herramientas.md](02-herramientas.md))
- **RF-10** Lista cerrada: `connector_status`, `list_providers`, `list_datasets`, `get_dataset_metadata`,
  `negotiate_access`, `get_negotiation`, `list_agreements`, `start_transfer`, `get_transfer`, `query_data_service`,
  `stop_transfer`. Se conservan los tres nombres del paper con semántica compatible.
- **RF-11** Allowlist: cada herramienta puede habilitarse/deshabilitarse en configuración; las deshabilitadas no se
  anuncian en `tools/list`.
- **RF-12** Descubrimiento paginado y filtrable (`query`, `keyword`, `limit`, `offset`) para no saturar el contexto
  (paper §V.B). `limit` máximo configurable (por defecto 50).
- **RF-13** Los proveedores se referencian por **alias** configurados (`provider-a`) o por DID; el servidor resuelve el
  DID y la dirección DSP. El LLM no necesita conocer `providerAddress`. Si un peer solo tiene `url`, el DID se lee de
  `<url>/.well-known/did.json` (los DIDs del ds-agent los genera el wallet en el onboarding, no son fijos).
- **RF-14** `negotiate_access` inicia la negociación y espera, hasta `wait_seconds`, a un estado estable; si el
  proveedor contraoferta, devuelve el estado y la contraoferta sin aceptarla.
- **RF-15** `start_transfer` crea una transferencia `http+pull` con `autoStart` y espera a `STARTED`.
- **RF-16** `query_data_service` lee datos a través del proxy del dataplane del consumidor usando el token de capacidad
  de la transferencia; el token **nunca** se devuelve al LLM ni se persiste en claro.
- **RF-17** Modo `direct` del paper (invocar `endpointURL` del data service sin contrato) solo disponible si
  `tools.query_data_service.allow_direct: true`; desactivado por defecto y marcado en auditoría.
- **RF-18** Herramienta compuesta opcional: `query_data_service` acepta `dataset_id` + `provider` y, si
  `orchestration.auto_contract: true`, encadena negociación → transferencia → consulta reutilizando acuerdos y
  transferencias vivas.
- **RF-19** Recursos MCP de solo lectura: `dsagent://status` (estado de conexión) y `dsagent://invocations/recent`.

### Conexión con el conector
- **RF-20** La conexión se define en `config.yaml`: URL base, versión de API, modo de auth, token/credenciales,
  cabecera del token, timeouts, TLS, peers.
- **RF-21** Toda clave es sobreescribible por entorno (`MCPDS_CONNECTOR_TOKEN`, …) mediante Viper. Los secretos pueden
  venir de fichero (`token_file`).
- **RF-22** Modos de autenticación: `none` (ds-agent en `oauth.provider: static`), `static` (token fijo), `oidc`
  (client credentials o password grant contra Keycloak, con refresco antes de expirar).
- **RF-23** Un *prober* periódico comprueba salud (`/health`, `/health/circuits`), versión DSP
  (`/.well-known/dspace-version`) e identidad/auth (`/api/v1/mates/myself`), y mantiene un estado
  `UNKNOWN | UP | DEGRADED | UNAUTHORIZED | DOWN`.
- **RF-24** Cada transición de estado se persiste con causa. El estado actual se expone por herramienta, recurso MCP y
  endpoint admin.
- **RF-25** Si el conector está `DOWN` o `UNAUTHORIZED`, las herramientas fallan rápido con un error explicativo
  (`connector_unavailable`, `connector_unauthorized`) en vez de agotar timeouts.

### Persistencia
- **RF-30** Registrar cada invocación MCP: id, sesión, cliente (`clientInfo`), herramienta, argumentos saneados, hash de
  argumentos, resultado (resumen y tamaño), error, duración, `trace_id`.
- **RF-31** Registrar cada llamada al ds-agent asociada a una invocación: método, plantilla de ruta, estado HTTP,
  duración, error, reintentos.
- **RF-32** Registrar operaciones de larga duración iniciadas por el MCP (negociaciones y transferencias) con su
  correlación (`negotiation_id`, `agreement_id`, `transfer_id`, `dataplane_id`, proveedor, dataset) para reutilizarlas
  entre sesiones.
- **RF-33** Registrar historial de estado de conexión y la última sonda.
- **RF-34** Política de retención configurable (días) con purga periódica.
- **RF-35** Backend SQLite por defecto (sin CGO); PostgreSQL opcional con la misma interfaz.

### Administración
- **RF-40** API admin y consola web embebida en todo binario: `/healthz`, `/readyz`, `/metrics`, `/admin/status`,
  `/admin/invocations`, `/admin/invocations/{id}`, `/admin/operations`, `/ui/`. Con transporte HTTP comparten el
  puerto de MCP; con stdio, o si `admin.addr` lo pide, tienen su propio listener. Protegido por token admin.
- **RF-41** CLI: `serve`, `eval`, `migrate`, `config print` (con secretos enmascarados), `version`.

### Visualización
- **RF-50** Pistas de visualización por dataset o distribución: el proveedor las publica en su catálogo
  (`eunomia:visualization`: gráfico, ejes, unidad, columnas, etiquetas) y la configuración local las sustituye. Se
  devuelven en `get_dataset_metadata` y `query_data_service`, saneadas y acotadas.
- **RF-51** Vista MCP Apps (`ui://mcp-dsagent/data-view`, `text/html;profile=mcp-app`) enlazada a
  `query_data_service`: tabla con orden, filtro y paginación, gráfico según la pista o inferido de las columnas, pasos
  del proceso y acciones (cargar todas las filas, cerrar la transferencia, elegir distribución, reintentar). Los
  clientes sin MCP Apps reciben el resultado de siempre; se puede desactivar con `tools.apps`.

## 5. Requisitos no funcionales

| Id | Categoría | Requisito |
|---|---|---|
| RNF-01 | No intrusión | Cero cambios en el ds-agent; solo API HTTP. |
| RNF-02 | Separación | Ninguna decisión de política/contrato en el MCP; solo secuenciación de llamadas y validación sintáctica. |
| RNF-03 | Arquitectura | Puertos y adaptadores: el núcleo no importa HTTP, MCP, SQL ni OTel. Nombres libres, sin dogmatismo. |
| RNF-04 | Observabilidad | Traza por invocación con spans hijos por llamada upstream; propagación W3C `traceparent` al ds-agent (que ya la soporta) para ver la cadena MCP → consumidor → proveedor en Jaeger. |
| RNF-05 | Observabilidad | Logs JSON (slog) a stderr con `trace_id`, `invocation_id`, `tool`. |
| RNF-06 | Observabilidad | Métricas: invocaciones, latencias, llamadas upstream, estado del conector, expiración de token, operaciones activas. |
| RNF-07 | Seguridad | Tokens y secretos redactados en logs, BD y respuestas. Token de dataplane solo en memoria. |
| RNF-08 | Seguridad | Validación estricta de entrada (schema + reglas: URNs, longitudes, sin CR/LF, sin hosts arbitrarios). |
| RNF-09 | Seguridad | En HTTP, auth de entrada (bearer estático o JWT) y límite de tamaño de petición. |
| RNF-10 | Robustez | Timeouts por llamada, reintentos con backoff solo en GET idempotentes, circuit breaker por host. |
| RNF-11 | Gobierno | Rate limit global y por herramienta (token bucket). |
| RNF-12 | Contexto LLM | Respuestas truncadas a `max_result_bytes` con indicador `truncated` y pista de paginación. |
| RNF-13 | Rendimiento | p95 de sobrecarga propia < 20 ms (sin contar el ds-agent). |
| RNF-14 | Portabilidad | Binario único estático, imagen distroless, Go 1.27. |
| RNF-15 | Reproducibilidad | Evaluación determinista ejecutable con un solo comando contra `ds-protocol/examples/docker-compose.yaml`. |
| RNF-16 | Contratos | Los esquemas de herramientas están versionados; un test golden falla si cambian sin subir versión (paper §VIII). |
| RNF-17 | Calidad | Cobertura de tests del núcleo ≥ 80 %; tests de adaptador contra un ds-agent falso (`httptest`). |

## 6. Supuestos y preguntas abiertas

| # | Tema | Situación | Decisión provisional |
|---|---|---|---|
| Q1 | ¿El proveedor avanza solo REQUESTED→AGREED? | No se ha confirmado en el código; el tutorial menciona una ruta de flujo automático que no existe. | El MCP espera; si queda en `OFFERED` devuelve `needs_decision`. Auto-verificación del lado consumidor configurable. |
| Q2 | ¿`bff-rpc/setup-request` (fuerza `autoStart`) o `rpc/setup-request` con `autoStart: true`? | Ambas existen; `rpc/*` de transferencias no está en el OpenAPI. | `rpc/setup-request` con `autoStart: true`; fallback configurable a `bff-rpc`. |
| Q3 | Forma de `/api/v1/mates` | Sin verificar campo a campo. | Adaptador tolerante; test de contrato contra el ds-agent real. |
| Q4 | Token de usuario en prod tras oauth2-proxy | `/dsp/.../rpc/*` pasa directo y el agente valida el token. | Enviar `Authorization: Bearer` por defecto; cabecera configurable (`x-eunomia-user-token`). |
| Q5 | Claim `role` en tokens de service account | Requiere mapper en el realm. | Documentar en despliegue; el prober detecta `UNAUTHORIZED`. |
| Q6 | Postman "Pull data" sin token | Contradice el proxy *fail-closed*. | Seguir el código: siempre `Authorization: Bearer <token>`. |
