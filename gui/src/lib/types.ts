// Shapes of the mcp-dsagent admin API (internal/admin, internal/core/model.go).

export type ConnectorState = "UP" | "DEGRADED" | "UNAUTHORIZED" | "DOWN" | "UNKNOWN";

export interface Circuit {
  host: string;
  state: string;
}

export interface ConnectorStatus {
  state: ConnectorState;
  base_url: string;
  auth_mode: string;
  participant?: { id: string; nick?: string; me?: boolean };
  dsp_versions?: string[];
  circuits?: Circuit[];
  token_expires_in_s?: number;
  last_probe_at?: string;
  last_ok_at?: string;
  latency_ms: number;
  consecutive_failures: number;
  last_error?: string;
}

export interface StateTransition {
  at: string;
  from: string;
  to: string;
  cause: string;
  detail?: string;
}

export interface StatusResponse {
  status: ConnectorStatus;
  transitions: StateTransition[] | null;
}

export interface Invocation {
  id: string;
  session_id: string;
  client_name?: string;
  client_version?: string;
  transport: string;
  tool: string;
  args?: string;
  args_hash: string;
  status: "running" | "ok" | "error" | string;
  error_code?: string;
  error_message?: string;
  result_summary?: string;
  result_bytes: number;
  truncated: boolean;
  upstream_count: number;
  connector_state?: string;
  trace_id?: string;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
}

export interface UpstreamCall {
  method: string;
  route: string;
  status_code: number;
  attempt: number;
  duration_ms: number;
  error?: string;
  at: string;
}

export interface Operation {
  id: string;
  kind: "negotiation" | "transfer" | string;
  provider_did: string;
  dataset_id?: string;
  offer_id?: string;
  agreement_id?: string;
  dataplane_id?: string;
  state: string;
  state_reason?: string;
  initiator: string;
  invocation_id?: string;
  created_at: string;
  updated_at: string;
  closed_at?: string;
}

export interface ToolDef {
  name: string;
  title?: string;
  description?: string;
  inputSchema?: JsonSchema;
  outputSchema?: JsonSchema;
  annotations?: {
    title?: string;
    readOnlyHint?: boolean;
    destructiveHint?: boolean;
    idempotentHint?: boolean;
    openWorldHint?: boolean;
  };
}

export interface JsonSchema {
  type?: string | string[];
  description?: string;
  properties?: Record<string, JsonSchema>;
  required?: string[];
  enum?: unknown[];
  pattern?: string;
  minimum?: number;
  maximum?: number;
  maxLength?: number;
  items?: JsonSchema;
  additionalProperties?: boolean | JsonSchema;
}

export interface ToolCallResult {
  is_error: boolean;
  result: Record<string, unknown>;
}

export interface ServerInfo {
  version: string;
  schema_version: string;
  transport: string;
  connector: string;
  gui: boolean;
  config: Record<string, unknown>;
}
