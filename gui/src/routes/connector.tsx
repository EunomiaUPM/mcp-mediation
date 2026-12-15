import { preparePage, QueryPanel } from "@eunomia/ui";
// Connection to the consumer ds-agent: health state machine, circuit breakers and recent transitions.
import { createFileRoute } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Loader2, RefreshCw } from "lucide-react";
import {
  Button,
  DataTable,
  FormatDate,
  InfoList,
  PageHeader,
  PageLayout,
  PageSection,
} from "@eunomia/ui";
import { StateBadge } from "@/components/StateBadge";
import { api, queries } from "@/lib/api";
import { ms } from "@/lib/format";
import type { Circuit, StateTransition } from "@/lib/types";

export const Route = createFileRoute("/connector")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(Promise.all([queryClient.prefetchQuery(queries.status())]));
  },
  component: Connector,
});

function Connector() {
  const qc = useQueryClient();
  const result = useQuery(queries.status());
  const { data } = result;
  const st = data?.status;
  const probe = useMutation({
    mutationFn: api.probe,
    onSuccess: (s) => {
      toast.success(`Probe finished: ${s.state}`);
      qc.invalidateQueries({ queryKey: ["status"] });
    },
  });
  const transitions = [...(data?.transitions ?? [])].reverse();

  return (
    <PageLayout>
      <PageHeader
        eyebrow="Connector"
        title="Consumer ds-agent"
        badge={<StateBadge state={st?.state} />}
        description={
          st?.last_error ??
          "Probed periodically; tools fail fast with connector_unavailable while it is DOWN."
        }
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => probe.mutate()}
            disabled={probe.isPending}
          >
            {probe.isPending ? <Loader2 className="animate-spin" /> : <RefreshCw />} Probe now
          </Button>
        }
      />
      <QueryPanel
        pending={result.isPending}
        failed={result.isError && !data}
        retry={result.refetch}
      >
        <div className="grid w-full gap-4 xl:grid-cols-3">
          <PageSection title="Connection">
            <InfoList
              items={[
                { label: "Base URL", value: st?.base_url },
                { label: "Participant", value: { type: "urn", value: st?.participant?.id } },
                { label: "Nick", value: st?.participant?.nick },
                { label: "Authentication", value: st?.auth_mode },
                {
                  label: "Token expires in",
                  value:
                    st?.token_expires_in_s !== undefined
                      ? `${Math.round(st.token_expires_in_s / 60)} min`
                      : "—",
                },
                { label: "DSP versions", value: st?.dsp_versions?.join(", ") },
                { label: "Latency", value: ms(st?.latency_ms) },
                { label: "Consecutive failures", value: String(st?.consecutive_failures ?? 0) },
                {
                  label: "Last probe",
                  value: st?.last_probe_at ? { type: "date", value: st.last_probe_at } : "—",
                },
                {
                  label: "Last OK",
                  value: st?.last_ok_at ? { type: "date", value: st.last_ok_at } : "never",
                },
              ]}
            />
          </PageSection>
          <PageSection title="Circuit breakers" className="xl:col-span-2">
            <DataTable<Circuit>
              data={st?.circuits ?? []}
              keyExtractor={(c) => c.host}
              hideToolbar
              paginated={false}
              emptyMessage="No host has been called yet"
              columns={[
                { header: "Host", cell: (c) => <code className="text-xs">{c.host}</code> },
                {
                  header: "State",
                  cell: (c) => <StateBadge state={c.state.toUpperCase().replace("-", "_")} />,
                },
              ]}
            />
          </PageSection>
        </div>
        <PageSection title="State transitions" className="w-full">
          <DataTable<StateTransition>
            data={transitions}
            keyExtractor={(t) => `${t.at}-${t.to}`}
            pageSize={10}
            hideToolbar
            emptyMessage="No transitions recorded"
            columns={[
              { header: "At", cell: (t) => <FormatDate date={t.at} /> },
              { header: "From", cell: (t) => <StateBadge state={t.from} /> },
              { header: "To", cell: (t) => <StateBadge state={t.to} /> },
              { header: "Cause", accessorKey: "cause" },
              {
                header: "Detail",
                cell: (t) => <span className="text-xs text-foreground-300">{t.detail ?? ""}</span>,
              },
            ]}
          />
        </PageSection>
      </QueryPanel>
    </PageLayout>
  );
}
