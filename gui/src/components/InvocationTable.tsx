// Table of tool invocations; a row opens its detail.
import { useNavigate } from "@tanstack/react-router";
import { DataTable, RelativeTime } from "@eunomia/ui";
import { StateBadge } from "@/components/StateBadge";
import { ms } from "@/lib/format";
import type { Invocation } from "@/lib/types";

export function InvocationTable({ data, compact }: { data: Invocation[]; compact?: boolean }) {
  const navigate = useNavigate();
  return (
    <DataTable<Invocation>
      data={data}
      keyExtractor={(i) => i.id}
      hideToolbar={compact}
      paginated={!compact}
      pageSize={10}
      emptyMessage="No invocations yet"
      emptyDescription="Calls from MCP clients and from this console show up here."
      onRowClick={(i) => navigate({ to: "/invocations/$id", params: { id: i.id } })}
      columns={[
        {
          header: "Started",
          cell: (i) => <RelativeTime date={i.started_at} />,
          sortValue: (i) => i.started_at,
          sortable: true,
        },
        {
          header: "Tool",
          cell: (i) => <code className="text-xs">{i.tool}</code>,
          searchValue: (i) => i.tool,
        },
        {
          header: "Status",
          cell: (i) => (
            <StateBadge state={i.status === "error" ? (i.error_code ?? "error") : i.status} />
          ),
        },
        {
          header: "Client",
          cell: (i) => <span className="text-xs text-foreground-300">{i.client_name ?? "—"}</span>,
        },
        { header: "Duration", cell: (i) => ms(i.duration_ms) },
        { header: "Upstream", accessorKey: "upstream_count" },
        {
          header: "Summary",
          cell: (i) => (
            <span className="line-clamp-1 max-w-[28rem] text-xs text-foreground-300">
              {i.error_message ?? i.result_summary ?? ""}
            </span>
          ),
        },
      ]}
    />
  );
}
