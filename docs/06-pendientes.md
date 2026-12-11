# 06 · Pendientes

Estado a 2026-12-11. Lo que funciona:
- las 11 herramientas;
- la consola embebida;
- `go test -race ./...` en verde;
- 46/46 requisitos con test de conformidad;
- E2E real contra dev:consumer y dev:provider.

Lo que sigue, por prioridad.

## P0 · Antes de enseñarlo o integrarlo

| # | Tarea | Por qué | Esfuerzo |
|---|---|---|---|
| 1 | **Primer commit y repositorio remoto** (¿`EunomiaUPM/mcp-dsagent`?) | Hay `git init` pero ningún commit; todo el trabajo está solo en disco. | S |
| 2 | **Revisar lo tocado fuera de este repo** | Ver el detalle debajo de la tabla. Decidir si se restaura o se queda. | S |
| 3 | **Publicar `@eunomia/ui` 0.3.0** como release `ui-v0.3.0` de ymir | El tarball de la release da 404; la GUI usa una copia empaquetada en `gui/vendor/`. Al publicarse, apuntar `package.json` a la URL y borrar `vendor/`. | S |
| 4 | **CI** (como `alexandria/.github/workflows/ci.yaml`) | Hoy nada se ejecuta solo. Pasos: `task check` (fmt, vet, `test -race`), conformidad, golden, `trace` (falla si baja de 46/46), `cover:core` ≥ 80 %, `govulncheck`, `pnpm typecheck` y `docker build`. | M |
| 5 | **Configurar un cliente MCP real** (Claude Desktop / Claude Code) y documentarlo en un README raíz | El paper evalúa con un LLM real. Aquí solo se ha validado con un subagente vía CLI. Falta el bloque `mcpServers` (stdio y HTTP) y una sesión grabada como evidencia. | S |

Detalle de la tarea 2, cambios fuera de este repo:
- `ds-protocol/static/vault/consumer/data/{db.json,private_key.json,public_key.json}`: reemplazados por los ejemplos (copias `*.bak`).
- `cert.json` del consumidor y del proveedor: reemplazados (copias `cert.json.bak`).
- `heimdall/Cargo.toml` y `Cargo.lock`: modificados (dependencias git de ymir).
- VCs añadidos a los wallets de dev.

## P1 · Huecos funcionales

| # | Tarea | Detalle |
|---|---|---|
| 6 | **Distribución en `rpc/setup-request`** (ds-agent) | El RPC no admite distribución; el proveedor elige por formato. Hace falta un campo `distributionId` en ds-agent; después, pasarlo desde `start_transfer` y `query_data_service`. Abrir issue o PR en ds-protocol. |
| 7 | **RPC de transferencia en `merged_openapi.json`** (ds-agent) | Solo están en `fe-gateway.yaml`; el test de contrato carga ambos como parche. |
| 8 | **Aprobación en el proveedor** | El autopilot (`eval autopilot`) es una herramienta de prueba. En un despliegue real hace falta una política de aceptación automática en ds-agent, o asumir que `query_data_service` devuelve `pending` hasta que un humano apruebe. |
| 9 | **Datos de ejemplo del proveedor** | El dataset "transport" tiene distribuciones sin conector y el proveedor responde 404. Completar el script de catálogo o quitar esas distribuciones. |
| 10 | **Mejoras menores del validador** | Alias del proveedor junto a los DID en todas las salidas; herramienta `list_transfers`; errores de esquema más legibles (hoy salen tal cual del SDK); `get_dataset_metadata.contract_status` con descripción y ofertas distinguibles. |
| 11 | **Identidad por usuario** | Todas las llamadas usan la cuenta de servicio del conector. Si varios usuarios comparten el MCP, propagar su identidad (del JWT entrante) a ds-agent o separar instancias. |
| 12 | **Docs desalineadas con decisiones** | `01-requisitos` RF-17 y `05-validacion` E1/E3 aún hablan del modo `direct`/`allow_direct`, que se descartó. Reescribir E1 como "réplica del paper vía consumidor" y regenerar el PDF. |

## P2 · Robustez y operación

| # | Tarea | Detalle |
|---|---|---|
| 13 | **Probar Postgres** | El store admite `pgx` pero los tests solo usan SQLite. Añadir un test de integración (`-tags integration`) contra el Postgres de dev. |
| 14 | **Probar modo `jwt` del transporte HTTP** | `inbound.go` valida JWT con JWKS pero no hay test. Cubrirlo con un JWKS en memoria (firma válida, `aud`/`iss` erróneos, expirado). |
| 15 | **TLS y despliegue** | `server.http.insecure` sirve para dev. Documentar el despliegue tras proxy (Caddy) y `allowed_origins`. Publicar la imagen (`publish-images.yaml` de alexandria). |
| 16 | **Observabilidad** | Hay métricas y trazas OTLP, pero ni dashboard ni alertas. Hace falta un dashboard Grafana (p50/p95 por herramienta, errores por código, estado del conector) en el stack de observabilidad de ds-protocol, y verificar la traza extremo a extremo MCP → ds-agent en Jaeger o Tempo. |
| 17 | **Evaluación del paper** | Informe de métricas (§5 de `05-validacion`): sobrecarga del MCP, llamadas upstream por herramienta, tiempo hasta `agreed`/`STARTED`, sobre N ejecuciones y no una sola. |

## P3 · Consola

| # | Tarea | Detalle |
|---|---|---|
| 18 | Tests de la GUI | Al menos un e2e con Playwright (entrar con token, playground, detalle de invocación), como `ds-protocol/gui/e2e`. |
| 19 | Tamaño del bundle | Vite avisa de chunks > 500 kB (Monaco). Usar `manualChunks` o carga diferida del visor JSON. |
| 20 | Tiempo real | Hoy hace polling cada 5 s; ds-agent usa `LiveProvider` por websocket. Opcional: SSE desde `/admin/events`. |
| 21 | Revisión visual | Revisado en escritorio oscuro; falta el tema claro, móvil y estados vacíos y de error. |
| 22 | Auditoría grande | La tabla de invocaciones pagina en cliente (máx. 500). Para producción, paginación en servidor (`serverSide` de `DataTable`). |

## Fuera de alcance (decidido)
- Contraofertas.
- Transferencias `http+push`.
- Modo `direct` sin contrato.
- Exponer el token de pull al LLM.
