// Badges for a tool's MCP behaviour annotations.
import { Badge } from "@eunomia/ui";
import type { ToolDef } from "@/lib/types";

export function ToolHints({ t }: { t: ToolDef }) {
  const a = t.annotations ?? {};
  return (
    <div className="flex flex-wrap gap-1">
      {a.readOnlyHint ? <Badge variant="info">read-only</Badge> : <Badge variant="warn">writes</Badge>}
      {a.destructiveHint && <Badge variant="danger">destructive</Badge>}
      {a.idempotentHint && <Badge variant="default">idempotent</Badge>}
      {a.openWorldHint && <Badge variant="default">external</Badge>}
    </div>
  );
}
