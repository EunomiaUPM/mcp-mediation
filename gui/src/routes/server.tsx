import { preparePage, QueryPanel } from "@eunomia/ui";
// This mcp-dsagent instance: version, transport and its effective configuration (secrets masked server-side).
import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Badge, InfoList, JsonViewer, PageHeader, PageLayout, PageSection } from "@eunomia/ui";
import { queries } from "@/lib/api";

export const Route = createFileRoute("/server")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(Promise.all([queryClient.prefetchQuery(queries.info())]));
  },
  component: Server,
});

function Server() {
  const result = useQuery(queries.info());
  const { data } = result;
  return (
    <PageLayout>
      <PageHeader
        eyebrow="Server"
        title="mcp-dsagent"
        badge={data && <Badge variant="code">{data.version}</Badge>}
        description="Effective configuration after config.yaml and MCPDS_* environment overrides. Secrets are masked."
      />
      <QueryPanel
        pending={result.isPending}
        failed={result.isError && !data}
        retry={result.refetch}
      >
        <div className="grid w-full gap-4 xl:grid-cols-3">
          <PageSection title="Instance">
            <InfoList
              items={[
                { label: "Version", value: data?.version },
                { label: "Tool schema", value: data?.schema_version },
                { label: "MCP transport", value: data?.transport },
                { label: "ds-agent", value: data?.connector },
                { label: "Embedded console", value: data?.gui ? "yes" : "no (dev server)" },
              ]}
            />
          </PageSection>
          <PageSection title="Configuration" className="xl:col-span-2">
            <JsonViewer value={data?.config ?? {}} maxHeightClass="max-h-[40rem]" />
          </PageSection>
        </div>
      </QueryPanel>
    </PageLayout>
  );
}
