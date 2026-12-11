// Small presentation helpers shared by pages.
import type { BadgeState } from "@eunomia/ui";

export function stateTone(state?: string): BadgeState {
  if (state && /^\d{3}$/.test(state)) {
    // HTTP status codes of upstream calls.
    return state < "300" ? "success" : state < "500" ? "warn" : "danger";
  }
  switch ((state ?? "").toUpperCase()) {
    case "UP":
    case "OK":
    case "FINALIZED":
    case "COMPLETED":
    case "STARTED":
    case "CLOSED":
    case "ACTIVE":
      return "success";
    case "DEGRADED":
    case "HALF_OPEN":
    case "REQUESTED":
    case "OFFERED":
    case "ACCEPTED":
    case "AGREED":
    case "VERIFIED":
    case "RUNNING":
      return "process";
    case "SUSPENDED":
    case "UNKNOWN":
      return "pause";
    case "DOWN":
    case "UNAUTHORIZED":
    case "TERMINATED":
    case "ERROR":
    case "OPEN":
      return "danger";
    default:
      return "default";
  }
}

export function ms(n?: number): string {
  if (n === undefined || n === null) return "—";
  return n >= 1000 ? `${(n / 1000).toFixed(n >= 10_000 ? 0 : 1)} s` : `${n} ms`;
}

export function percentile(values: number[], p: number): number | undefined {
  if (values.length === 0) return undefined;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.floor((sorted.length * p) / 100))];
}
