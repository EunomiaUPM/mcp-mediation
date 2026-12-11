// Audit log of every tool call (MCP clients and this console), filterable by tool and status.
import { useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { PageHeader, PageLayout, SegmentedControl } from "@eunomia/ui";
import { InvocationTable } from "@/components/InvocationTable";
import { queries } from "@/lib/api";

export const Route = createFileRoute("/invocations/")({ component: Invocations });

type StatusFilter = "" | "ok" | "error" | "running";
type Window = "1h" | "24h" | "168h" | "";

function Invocations() {
  const [status, setStatus] = useState<StatusFilter>("");
  const [since, setSince] = useState<Window>("24h");
  const { data = [] } = useQuery(queries.invocations({ status, since, limit: 500 }));
  return (
    <PageLayout>
      <PageHeader
        title="Invocations"
        eyebrow="Audit"
        description="Every tool call with its arguments, outcome and the ds-agent calls it made. Secrets are redacted before storage."
        actions={
          <div className="flex gap-2">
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
      <div className="w-full">
        <InvocationTable data={data} />
      </div>
    </PageLayout>
  );
}
