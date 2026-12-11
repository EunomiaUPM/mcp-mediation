// Negotiations and transfers this mediator started on the consumer ds-agent, with their latest known state.
import { useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { DataTable, Identifier, PageHeader, PageLayout, RelativeTime, SegmentedControl } from "@eunomia/ui";
import { StateBadge } from "@/components/StateBadge";
import { queries } from "@/lib/api";
import type { Operation } from "@/lib/types";

export const Route = createFileRoute("/operations")({ component: Operations });

type Kind = "" | "negotiation" | "transfer";

function Operations() {
  const navigate = useNavigate();
  const [kind, setKind] = useState<Kind>("");
  const { data = [] } = useQuery(queries.operations({ kind, limit: 500 }));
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
      <div className="w-full">
        <DataTable<Operation>
          data={data}
          keyExtractor={(o) => o.id}
          pageSize={20}
          emptyMessage="No negotiations or transfers yet"
          emptyDescription="query_data_service and negotiate_contract create them."
          onRowClick={(o) => o.invocation_id && navigate({ to: "/invocations/$id", params: { id: o.invocation_id } })}
          filters={[
            {
              id: "state",
              label: "State",
              defaultValue: "all",
              options: [{ label: "Any state", value: "all" }, ...[...new Set(data.map((o) => o.state))].map((s) => ({ label: s, value: s }))],
              accessorKey: "state",
            },
          ]}
          columns={[
            { header: "Kind", cell: (o) => <span className="capitalize">{o.kind}</span> },
            { header: "Process", cell: (o) => <Identifier value={o.id} copyable />, searchValue: (o) => o.id },
            { header: "State", cell: (o) => <StateBadge state={o.state} /> },
            { header: "Dataset", cell: (o) => (o.dataset_id ? <Identifier value={o.dataset_id} /> : "—"), searchValue: (o) => o.dataset_id ?? "" },
            { header: "Provider", cell: (o) => <Identifier value={o.provider_did} />, searchValue: (o) => o.provider_did },
            { header: "Agreement", cell: (o) => (o.agreement_id ? <Identifier value={o.agreement_id} copyable /> : "—") },
            { header: "Initiator", accessorKey: "initiator" },
            { header: "Updated", cell: (o) => <RelativeTime date={o.updated_at} />, sortable: true, sortValue: (o) => o.updated_at },
          ]}
        />
      </div>
    </PageLayout>
  );
}
