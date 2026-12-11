# mcp-dsagent · documentación de diseño

Capa de mediación MCP, en Go, sobre la API del ds-agent de Eunomia. Reescritura y ampliación de
[`jaimealruiz/mcp-dsp`](https://github.com/jaimealruiz/mcp-dsp) para validar el paper arXiv 2609.30341.

| Documento | Contenido |
|---|---|
| [01-requisitos.md](01-requisitos.md) | Contexto, alcance, actores, requisitos funcionales y no funcionales, preguntas abiertas |
| [02-herramientas.md](02-herramientas.md) | Catálogo cerrado de 11 herramientas, esquemas, mapeo a la API del ds-agent, errores |
| [03-flujos.md](03-flujos.md) | Secuencias: arranque, invocación, paper, negociación, transferencia, compuesta, estado de conexión, OIDC |
| [04-diseno.md](04-diseno.md) | Arquitectura de puertos y adaptadores, paquetes, interfaces, persistencia, config, observabilidad, seguridad, pruebas, hitos |
| [05-validacion.md](05-validacion.md) | Correspondencia con el paper, entorno y escenarios de evaluación, criterios |
| [../deploy/config.example.yaml](../deploy/config.example.yaml) | Configuración completa de ejemplo (sobreescribible con `MCPDS_*`) |

Fuente de la API: código de `ds-protocol` (rama actual), `static/specs/openapi/merged_openapi.json`, colección Postman y
tutoriales. Las rutas RPC de transferencias (`/dsp/current/transfers/rpc/*`) no están en el OpenAPI y se han tomado del
código.
