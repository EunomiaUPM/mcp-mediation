// One invocation: outcome, the (redacted) arguments and the ds-agent calls it made, in order.
import { createFileRoute, Link } from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import { Button, DataTable, FormatDate, InfoList, JsonViewer, PageHeader, PageLayout, PageSection } from "@eunomia/ui";
import { Play } from "lucide-react";
import { StateBadge } from "@/components/StateBadge";
import { queries } from "@/lib/api";
import { ms } from "@/lib/format";
import type { UpstreamCall } from "@/lib/types";

export const Route = createFileRoute("/invocations/$id")({
  loader: ({ context, params }) => context.queryClient.ensureQueryData(queries.invocation(params.id)),
  component: InvocationDetail,
});

function parse(s?: string): unknown {
  if (!s) return {};
  try {
    return JSON.parse(s);
  } catch {
    return s;
  }
}

function InvocationDetail() {
  const { id } = Route.useParams();
  const { data } = useSuspenseQuery(queries.invocation(id));
  const inv = data.invocation;
  const statusLabel = inv.status === "error" ? (inv.error_code ?? "error") : inv.status;
  return (
    <PageLayout>
      <PageHeader
        eyebrow="Invocation"
        title={<code>{inv.tool}</code>}
        badge={<StateBadge state={statusLabel} />}
        description={inv.error_message ?? inv.result_summary}
        actions={
          <Link to="/tools/$name" params={{ name: inv.tool }} search={{ args: inv.args }}>
            <Button variant="outline" size="sm">
              <Play /> Run again
            </Button>
          </Link>
        }
      />
      <div className="grid w-full gap-4 xl:grid-cols-3">
        <PageSection title="Details">
          <InfoList
            items={[
              { label: "Invocation", value: inv.id },
              { label: "Started", value: { type: "date", value: inv.started_at } },
              { label: "Duration", value: ms(inv.duration_ms) },
              { label: "Client", value: [inv.client_name, inv.client_version].filter(Boolean).join(" ") || "—" },
              { label: "Transport", value: inv.transport },
              { label: "Session", value: inv.session_id },
              { label: "Result", value: `${inv.result_bytes} bytes${inv.truncated ? " (truncated)" : ""}` },
              { label: "Connector at the time", value: inv.connector_state ? { type: "status", value: inv.connector_state } : "—" },
              { label: "Trace", value: inv.trace_id ?? "—" },
            ]}
          />
        </PageSection>
        <PageSection title="Arguments" className="xl:col-span-2">
          <JsonViewer value={parse(inv.args)} maxHeightClass="max-h-[24rem]" />
        </PageSection>
      </div>
      <PageSection title={`ds-agent calls (${data.upstream_calls.length})`} className="w-full">
        <DataTable<UpstreamCall>
          data={data.upstream_calls}
          keyExtractor={(c) => `${c.at}-${c.route}-${c.attempt}`}
          hideToolbar
          paginated={false}
          emptyMessage="This invocation did not call the ds-agent"
          columns={[
            { header: "At", cell: (c) => <FormatDate date={c.at} /> },
            { header: "Method", cell: (c) => <code className="text-xs">{c.method}</code> },
            { header: "Route", cell: (c) => <code className="text-xs">{c.route}</code> },
            {
              header: "Status",
              cell: (c) => <StateBadge state={c.status_code ? String(c.status_code) : "ERROR"} />,
            },
            { header: "Attempt", accessorKey: "attempt" },
            { header: "Duration", cell: (c) => ms(c.duration_ms) },
            { header: "Error", cell: (c) => <span className="text-xs text-danger-700 dark:text-danger-300">{c.error ?? ""}</span> },
          ]}
        />
      </PageSection>
    </PageLayout>
  );
}
