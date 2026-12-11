// Builds a starting argument object from a tool's JSON input schema, for the playground editor.
import type { JsonSchema } from "./types";

export function exampleArgs(schema?: JsonSchema): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  const props = schema?.properties ?? {};
  for (const key of schema?.required ?? []) {
    out[key] = exampleValue(props[key]);
  }
  return out;
}

function exampleValue(s?: JsonSchema): unknown {
  if (!s) return "";
  if (s.enum?.length) return s.enum[0];
  const t = Array.isArray(s.type) ? s.type.find((x) => x !== "null") : s.type;
  switch (t) {
    case "integer":
    case "number":
      return s.minimum ?? 0;
    case "boolean":
      return false;
    case "array":
      return [];
    case "object":
      return {};
    default:
      return "";
  }
}
