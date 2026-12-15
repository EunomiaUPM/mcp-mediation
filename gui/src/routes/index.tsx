import { preparePage, QueryPanel } from "@eunomia/ui";
// Overview: connector health, activity of the last 24 hours and the latest invocations.
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, ArrowLeftRight, Clock, ScrollText } from "lucide-react";
import {
  DataTable,
  InfoList,
  PageHeader,
  PageLayout,
  PageSection,
  RelativeTime,
  StatTile,
} from "@eunomia/ui";
import { InvocationTable } from "@/components/InvocationTable";
import { StateBadge } from "@/components/StateBadge";
import { queries } from "@/lib/api";
import { ms, percentile } from "@/lib/format";
import type { Invocation } from "@/lib/types";

export const Route = createFileRoute("/")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(
        Promise.all([
          queryClient.prefetchQuery(queries.status()),
          queryClient.prefetchQuery(queries.invocations({ since: "24h", limit: 500 })),
          queryClient.prefetchQuery(queries.operations({ limit: 200 })),
        ]),
      );
  },
  component: Overview,
});

interface ToolStats {
  tool: string;
  calls: number;
  errors: number;
  p50?: number;
  p95?: number;
  last: string;
}

function toolStats(list: Invocation[]): ToolStats[] {
  const by = new Map<string, Invocation[]>();
  list.forEach((i) => by.set(i.tool, [...(by.get(i.tool) ?? []), i]));
  return [...by.entries()]
    .map(([tool, items]) => {
      const d = items.filter((i) => i.status !== "running").map((i) => i.duration_ms);
      return {
        tool,
        calls: items.length,
        errors: items.filter((i) => i.status === "error").length,
        p50: percentile(d, 50),
        p95: percentile(d, 95),
        last: items[0].started_at,
      };
    })
    .sort((a, b) => b.calls - a.calls);
}

function Overview() {
  const navigate = useNavigate();
  const status = useQuery(queries.status());
  const day = useQuery(queries.invocations({ since: "24h", limit: 500 }));
  const ops = useQuery(queries.operations({ limit: 200 }));
  const st = status.data?.status;
  const inv = day.data ?? [];
  const errors = inv.filter((i) => i.status === "error").length;
  const open = (ops.data ?? []).filter(
    (o) => !o.closed_at && !["FINALIZED", "COMPLETED", "TERMINATED"].includes(o.state),
  );

  return (
    <PageLayout>
      <PageHeader
        title="MCP mediation"
        eyebrow="Overview"
        badge={<StateBadge state={st?.state} />}
        description={
          st
            ? `Connected to ${st.base_url} as ${st.participant?.nick ?? st.participant?.id ?? "unknown participant"}`
            : status.isError
              ? "Connector state unavailable"
              : "Loading connector state…"
        }
      />
      <QueryPanel
        pending={status.isPending || day.isPending || ops.isPending}
        failed={[status, day, ops].some((q) => q.isError && !q.data)}
        retry={() => {
          void status.refetch();
          void day.refetch();
          void ops.refetch();
        }}
      >
        <div className="mb-6 grid w-full grid-cols-2 gap-3 lg:grid-cols-4">
          <StatTile
            label="Invocations (24 h)"
            value={inv.length}
            icon={ScrollText}
            to="/invocations"
          />
          <StatTile
            label="Errors (24 h)"
            value={errors}
            icon={AlertTriangle}
            to="/invocations"
            hint={inv.length ? `${Math.round((errors / inv.length) * 100)}% of calls` : undefined}
          />
          <StatTile
            label="Open operations"
            value={open.length}
            icon={ArrowLeftRight}
            to="/operations"
          />
          <StatTile
            label="Connector latency (ms)"
            value={st?.latency_ms}
            icon={Clock}
            to="/connector"
            hint={st?.last_probe_at ? <RelativeTime date={st.last_probe_at} /> : undefined}
          />
        </div>
        <div className="grid w-full gap-4 xl:grid-cols-3">
          <PageSection title="Tools in the last 24 hours" className="xl:col-span-2">
            <DataTable<ToolStats>
              data={toolStats(inv)}
              keyExtractor={(t) => t.tool}
              hideToolbar
              paginated={false}
              emptyMessage="No tool was called in the last 24 hours"
              onRowClick={(t) => navigate({ to: "/tools/$name", params: { name: t.tool } })}
              columns={[
                { header: "Tool", cell: (t) => <code className="text-xs">{t.tool}</code> },
                { header: "Calls", accessorKey: "calls" },
                {
                  header: "Errors",
                  cell: (t) =>
                    t.errors ? (
                      <span className="text-danger-700 dark:text-danger-300">{t.errors}</span>
                    ) : (
                      "0"
                    ),
                },
                { header: "p50", cell: (t) => ms(t.p50) },
                { header: "p95", cell: (t) => ms(t.p95) },
                { header: "Last call", cell: (t) => <RelativeTime date={t.last} /> },
              ]}
            />
          </PageSection>
          <PageSection title="Connector">
            <InfoList
              items={[
                { label: "State", value: { type: "status", value: st?.state ?? "UNKNOWN" } },
                { label: "ds-agent", value: st?.base_url },
                { label: "Participant", value: { type: "urn", value: st?.participant?.id } },
                { label: "Authentication", value: st?.auth_mode },
                { label: "DSP versions", value: st?.dsp_versions?.join(", ") },
                {
                  label: "Last OK",
                  value: st?.last_ok_at ? { type: "date", value: st.last_ok_at } : "never",
                },
                ...(st?.last_error ? [{ label: "Last error", value: st.last_error }] : []),
              ]}
            />
          </PageSection>
        </div>
        <PageSection title="Latest invocations" className="w-full">
          <InvocationTable data={inv.slice(0, 10)} compact />
        </PageSection>
      </QueryPanel>
    </PageLayout>
  );
}
