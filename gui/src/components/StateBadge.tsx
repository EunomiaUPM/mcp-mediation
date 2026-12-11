// A state badge coloured with the ds-agent status palette.
import { Badge } from "@eunomia/ui";
import { stateTone } from "@/lib/format";

export function StateBadge({ state }: { state?: string }) {
  if (!state) return <span className="text-foreground-400">—</span>;
  return (
    <Badge variant="status" state={stateTone(state) ?? undefined}>
      {state}
    </Badge>
  );
}
