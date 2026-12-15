import { preparePage, QueryPanel, ProcessId } from "@eunomia/ui";
// Negotiations and transfers this mediator started on the consumer ds-agent, with their latest known state.
import { useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery, keepPreviousData } from "@tanstack/react-query";
import {
  DataTable,
  Identifier,
  PageHeader,
  PageLayout,
  RelativeTime,
  SegmentedControl,
} from "@eunomia/ui";
import { StateBadge } from "@/components/StateBadge";
import { queries } from "@/lib/api";
import type { Operation } from "@/lib/types";

export const Route = createFileRoute("/operations")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(
        Promise.all([queryClient.prefetchQuery(queries.operations({ kind: "", limit: 500 }))]),
      );
  },
  component: Operations,
});

type Kind = "" | "negotiation" | "transfer";

function Operations() {
  const navigate = useNavigate();
  const [kind, setKind] = useState<Kind>("");
  const list = useQuery({
    ...queries.operations({ kind, limit: 500 }),
    placeholderData: keepPreviousData,
  });
  const data = list.data ?? [];
  return (
    <PageLayout>
      <PageHeader
        title="Operations"
        eyebrow="DSP processes"
        description="Contract negotiations and transfers started through MCP (tagged eunomia:agent = mcp). Pull tokens are never stored."
        actions={
          <SegmentedControl<Kind>
            ariaLabel="Kind"
            value={kind}
            onChange={setKind}
            options={[
              { value: "", label: "All" },
              { value: "negotiation", label: "Negotiations" },
              { value: "transfer", label: "Transfers" },
            ]}
          />
        }
      />
      <QueryPanel pending={list.isPending} failed={list.isError && !list.data} retry={list.refetch}>
        <div className="record-list w-full" aria-busy={list.isPlaceholderData}>
          {list.isPlaceholderData && (
            <span className="sr-only" role="status">
              Updating records
            </span>
          )}
          {list.isError && list.data && (
            <div role="alert">
              Refresh failed. Showing previous results.{" "}
              <button className="underline" onClick={() => void list.refetch()}>
                Retry
              </button>
            </div>
          )}
          <DataTable<Operation>
            data={data}
            keyExtractor={(o) => o.id}
            pageSize={10}
            emptyMessage="No negotiations or transfers yet"
            emptyDescription="query_data_service and negotiate_contract create them."
            onRowClick={(o) =>
              o.invocation_id &&
              navigate({ to: "/invocations/$id", params: { id: o.invocation_id } })
            }
            filters={[
              {
                id: "state",
                label: "State",
                defaultValue: "all",
                options: [
                  { label: "Any state", value: "all" },
                  ...[...new Set(data.map((o) => o.state))].map((s) => ({ label: s, value: s })),
                ],
                accessorKey: "state",
              },
            ]}
            columns={[
              { header: "Kind", cell: (o) => <span className="capitalize">{o.kind}</span> },
              {
                header: "Process",
                cell: (o) =>
                  o.invocation_id ? (
                    <ProcessId
                      id={o.id}
                      items={data}
                      open={() =>
                        void navigate({ to: "/invocations/$id", params: { id: o.invocation_id! } })
                      }
                    />
                  ) : (
                    <Identifier value={o.id} copyable />
                  ),
                searchValue: (o) => o.id,
              },
              { header: "State", cell: (o) => <StateBadge state={o.state} /> },
              {
                header: "Dataset",
                cell: (o) => (o.dataset_id ? <Identifier value={o.dataset_id} /> : "—"),
                searchValue: (o) => o.dataset_id ?? "",
              },
              {
                header: "Provider",
                cell: (o) => <Identifier value={o.provider_did} />,
                searchValue: (o) => o.provider_did,
              },
              {
                header: "Agreement",
                cell: (o) =>
                  o.agreement_id ? <Identifier value={o.agreement_id} copyable /> : "—",
              },
              { header: "Initiator", accessorKey: "initiator" },
              {
                header: "Updated",
                cell: (o) => <RelativeTime date={o.updated_at} />,
                sortable: true,
                sortValue: (o) => o.updated_at,
              },
            ]}
          />
        </div>
      </QueryPanel>
    </PageLayout>
  );
}
