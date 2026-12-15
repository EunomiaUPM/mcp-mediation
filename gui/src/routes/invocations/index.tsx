import { preparePage, QueryPanel } from "@eunomia/ui";
// Audit log of every tool call (MCP clients and this console), filterable by tool and status.
import { useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useQuery, keepPreviousData } from "@tanstack/react-query";
import { PageHeader, PageLayout, SegmentedControl } from "@eunomia/ui";
import { InvocationTable } from "@/components/InvocationTable";
import { queries } from "@/lib/api";

export const Route = createFileRoute("/invocations/")({
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(
        Promise.all([
          queryClient.prefetchQuery(queries.invocations({ status: "", since: "24h", limit: 500 })),
        ]),
      );
  },
  component: Invocations,
});

type StatusFilter = "" | "ok" | "error" | "running";
type Window = "1h" | "24h" | "168h" | "";

function Invocations() {
  const [status, setStatus] = useState<StatusFilter>("");
  const [since, setSince] = useState<Window>("24h");
  const list = useQuery({
    ...queries.invocations({ status, since, limit: 500 }),
    placeholderData: keepPreviousData,
  });
  const data = list.data ?? [];
  return (
    <PageLayout>
      <PageHeader
        title="Invocations"
        eyebrow="Audit"
        description="Every tool call with its arguments, outcome and the ds-agent calls it made. Secrets are redacted before storage."
        actions={
          <div className="flex flex-wrap gap-2">
            <SegmentedControl<Window>
              ariaLabel="Time window"
              value={since}
              onChange={setSince}
              options={[
                { value: "1h", label: "1 h" },
                { value: "24h", label: "24 h" },
                { value: "168h", label: "7 d" },
                { value: "", label: "All" },
              ]}
            />
            <SegmentedControl<StatusFilter>
              ariaLabel="Status"
              value={status}
              onChange={setStatus}
              options={[
                { value: "", label: "Any" },
                { value: "ok", label: "OK" },
                { value: "error", label: "Errors" },
                { value: "running", label: "Running" },
              ]}
            />
          </div>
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
          <InvocationTable data={data} />
        </div>
      </QueryPanel>
    </PageLayout>
  );
}
