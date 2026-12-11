// Client of the mcp-dsagent admin API; the admin token lives in sessionStorage only.
import { queryOptions } from "@tanstack/react-query";
import type {
  Invocation,
  Operation,
  ServerInfo,
  StatusResponse,
  ToolCallResult,
  ToolDef,
  UpstreamCall,
} from "./types";

const TOKEN_KEY = "mcpds.adminToken";
export const UNAUTHORIZED = "mcpds:unauthorized";

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

export const adminToken = {
  get: () => sessionStorage.getItem(TOKEN_KEY) ?? "",
  set: (t: string) => sessionStorage.setItem(TOKEN_KEY, t),
  clear: () => sessionStorage.removeItem(TOKEN_KEY),
};

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  const token = adminToken.get();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (init.body) headers.set("Content-Type", "application/json");
  const res = await fetch(path, { ...init, headers });
  if (res.status === 401) {
    window.dispatchEvent(new Event(UNAUTHORIZED));
    throw new ApiError(401, "The admin token was rejected");
  }
  const text = await res.text();
  const body = text ? JSON.parse(text) : null;
  if (!res.ok) throw new ApiError(res.status, body?.error ?? res.statusText);
  return body as T;
}

export const api = {
  status: () => request<StatusResponse>("/admin/status"),
  probe: () => request<StatusResponse["status"]>("/admin/probe", { method: "POST" }),
  info: () => request<ServerInfo>("/admin/info"),
  invocations: (p: { tool?: string; status?: string; limit?: number; since?: string } = {}) => {
    const q = new URLSearchParams();
    Object.entries(p).forEach(([k, v]) => v !== undefined && v !== "" && q.set(k, String(v)));
    return request<Invocation[] | null>(`/admin/invocations?${q}`).then((r) => r ?? []);
  },
  invocation: (id: string) =>
    request<{ invocation: Invocation; upstream_calls: UpstreamCall[] }>(`/admin/invocations/${encodeURIComponent(id)}`),
  operations: (p: { kind?: string; limit?: number } = {}) => {
    const q = new URLSearchParams();
    Object.entries(p).forEach(([k, v]) => v !== undefined && v !== "" && q.set(k, String(v)));
    return request<Operation[] | null>(`/admin/operations?${q}`).then((r) => r ?? []);
  },
  tools: () => request<ToolDef[]>("/admin/tools"),
  call: (tool: string, args: Record<string, unknown>) =>
    request<ToolCallResult>(`/admin/tools/${encodeURIComponent(tool)}/call`, {
      method: "POST",
      body: JSON.stringify(args),
    }),
};

// Query options shared by routes (loaders) and components; live views refetch every few seconds.
export const queries = {
  status: () => queryOptions({ queryKey: ["status"], queryFn: api.status, refetchInterval: 5000 }),
  info: () => queryOptions({ queryKey: ["info"], queryFn: api.info, staleTime: 60_000 }),
  invocations: (p: Parameters<typeof api.invocations>[0] = {}) =>
    queryOptions({ queryKey: ["invocations", p], queryFn: () => api.invocations(p), refetchInterval: 5000 }),
  invocation: (id: string) => queryOptions({ queryKey: ["invocation", id], queryFn: () => api.invocation(id) }),
  operations: (p: Parameters<typeof api.operations>[0] = {}) =>
    queryOptions({ queryKey: ["operations", p], queryFn: () => api.operations(p), refetchInterval: 5000 }),
  tools: () => queryOptions({ queryKey: ["tools"], queryFn: api.tools, staleTime: 60_000 }),
};
