import { preparePage, QueryPanel } from "@eunomia/ui";
// The closed list of MCP tools this server exposes, with their behaviour hints.
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Badge, DataTable, PageHeader, PageLayout } from "@eunomia/ui";
import { ToolHints } from "@/components/ToolHints";
import { queries } from "@/lib/api";
import type { ToolDef } from "@/lib/types";

export const Route = createFileRoute("/tools/")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(
        Promise.all([
          queryClient.prefetchQuery(queries.tools()),
          queryClient.prefetchQuery(queries.info()),
        ]),
      );
  },
  component: Tools,
});

function Tools() {
  const navigate = useNavigate();
  const list = useQuery(queries.tools());
  const info = useQuery(queries.info());
  const data = list.data ?? [];
  return (
    <PageLayout>
      <PageHeader
        title="Tools"
        eyebrow="MCP"
        badge={info.data && <Badge variant="code">schema {info.data.schema_version}</Badge>}
        description="What an LLM can ask for. Each call is validated, rate-limited and audited, and routed to the authenticated ds-agent API."
      />
      <QueryPanel pending={list.isPending} failed={list.isError && !list.data} retry={list.refetch}>
        <div className="record-list w-full" aria-busy={list.isPending}>
          <DataTable<ToolDef>
            data={data}
            keyExtractor={(t) => t.name}
            paginated={false}
            emptyMessage="No tools are enabled (tools.enabled)"
            onRowClick={(t) => navigate({ to: "/tools/$name", params: { name: t.name } })}
            columns={[
              {
                header: "Tool",
                cell: (t) => <code className="text-xs font-medium">{t.name}</code>,
                searchValue: (t) => t.name,
              },
              { header: "Title", cell: (t) => t.annotations?.title ?? t.title ?? "" },
              {
                header: "Description",
                cell: (t) => (
                  <span className="line-clamp-2 max-w-[40rem] text-xs text-foreground-300">
                    {t.description}
                  </span>
                ),
                searchValue: (t) => t.description ?? "",
              },
              { header: "Hints", cell: (t) => <ToolHints t={t} /> },
            ]}
          />
        </div>
      </QueryPanel>
    </PageLayout>
  );
}
