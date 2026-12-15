import { preparePage, QueryPanel } from "@eunomia/ui";
// Tool playground: the schema of one tool and a form to call it through the audited console session.
import { useEffect, useMemo, useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Loader2, Play, RotateCcw } from "lucide-react";
import {
  Badge,
  Button,
  InfoList,
  JsonViewer,
  PageHeader,
  PageLayout,
  PageSection,
  Textarea,
} from "@eunomia/ui";
import { ToolHints } from "@/components/ToolHints";
import { api, queries } from "@/lib/api";
import { exampleArgs } from "@/lib/schemaForm";
import type { JsonSchema, ToolCallResult } from "@/lib/types";

export const Route = createFileRoute("/tools/$name")({
  validateSearch: (s: Record<string, unknown>): { args?: string } =>
    typeof s.args === "string" ? { args: s.args } : {},
  loader: ({ context: { queryClient } }) => {
    if (queryClient.getQueryData(["console-ready"]))
      return preparePage(Promise.all([queryClient.prefetchQuery(queries.tools())]));
  },
  component: ToolPlayground,
});

function typeOf(s: JsonSchema): string {
  const t = Array.isArray(s.type)
    ? s.type.filter((x) => x !== "null").join(" | ")
    : (s.type ?? "any");
  const range =
    s.minimum !== undefined || s.maximum !== undefined
      ? ` ${s.minimum ?? ""}–${s.maximum ?? ""}`
      : "";
  return s.enum ? s.enum.map(String).join(" | ") : t + range;
}

function ToolPlayground() {
  const { name } = Route.useParams();
  const search = Route.useSearch();
  const qc = useQueryClient();
  const tools = useQuery(queries.tools());
  const tool = tools.data?.find((t) => t.name === name);
  const initial = useMemo(() => {
    if (search.args) {
      try {
        return JSON.stringify(JSON.parse(search.args), null, 2);
      } catch {
        /* fall through to the schema example */
      }
    }
    return JSON.stringify(exampleArgs(tool?.inputSchema), null, 2);
  }, [search.args, tool]);
  const [text, setText] = useState(initial);
  const [parseError, setParseError] = useState<string>();
  const [result, setResult] = useState<ToolCallResult & { ms: number }>();
  useEffect(() => setText(initial), [initial]);

  const run = useMutation({
    mutationFn: async () => {
      const args = JSON.parse(text || "{}");
      const t0 = performance.now();
      const r = await api.call(name, args);
      return { ...r, ms: Math.round(performance.now() - t0) };
    },
    onSuccess: (r) => {
      setResult(r);
      qc.invalidateQueries({ queryKey: ["invocations"] });
      qc.invalidateQueries({ queryKey: ["operations"] });
    },
  });

  const submit = () => {
    try {
      JSON.parse(text || "{}");
      setParseError(undefined);
      run.mutate();
    } catch (e) {
      setParseError(e instanceof Error ? e.message : String(e));
    }
  };

  const props = Object.entries(tool?.inputSchema?.properties ?? {});
  const required = new Set(tool?.inputSchema?.required ?? []);
  const meta = (result?.result?.meta ?? {}) as { invocation_id?: string };

  if (!tools.data)
    return (
      <PageLayout>
        <PageHeader title={name} />
        <QueryPanel pending={tools.isPending} failed={tools.isError} retry={tools.refetch}>
          {null}
        </QueryPanel>
      </PageLayout>
    );
  return (
    <PageLayout>
      <PageHeader
        eyebrow="Tool"
        title={<code>{name}</code>}
        badge={tool && <ToolHints t={tool} />}
        description={tool?.annotations?.title ?? tool?.title}
      />
      <div className="grid w-full gap-4 xl:grid-cols-5">
        <div className="flex flex-col gap-4 xl:col-span-2">
          <PageSection title="What it does">
            <p className="whitespace-pre-line text-sm leading-relaxed text-foreground-200">
              {tool?.description ?? "…"}
            </p>
          </PageSection>
          <PageSection title="Arguments">
            {props.length === 0 ? (
              <p className="text-xs text-foreground-400">This tool takes no arguments.</p>
            ) : (
              <InfoList
                items={props.map(([k, s]) => ({
                  label: `${k}${required.has(k) ? " *" : ""}`,
                  value: {
                    type: "custom" as const,
                    content: (
                      <div className="flex flex-col gap-0.5">
                        <code className="text-2xs text-brand-sky">{typeOf(s)}</code>
                        <span className="text-xs text-foreground-300">{s.description}</span>
                      </div>
                    ),
                  },
                }))}
              />
            )}
          </PageSection>
        </div>
        <div className="flex flex-col gap-4 xl:col-span-3">
          <PageSection
            title="Try it"
            action={
              <div className="flex gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setText(JSON.stringify(exampleArgs(tool?.inputSchema), null, 2))}
                >
                  <RotateCcw /> Reset
                </Button>
                <Button size="sm" onClick={submit} disabled={run.isPending}>
                  {run.isPending ? <Loader2 className="animate-spin" /> : <Play />} Call tool
                </Button>
              </div>
            }
          >
            <Textarea
              aria-label="Tool arguments (JSON)"
              spellCheck={false}
              className="min-h-[12rem] font-mono text-xs"
              value={text}
              onChange={(e) => setText(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === "Enter") submit();
              }}
            />
            <p className="mt-2 text-2xs text-foreground-400">
              {parseError ? (
                <span className="text-danger-700 dark:text-danger-300">
                  Invalid JSON: {parseError}
                </span>
              ) : (
                <>
                  Runs through the same validation, rate limit and audit as an MCP client (client
                  “mcp-dsagent-console”). ⌘/Ctrl + Enter to run. Tools that read data may negotiate
                  a contract and start a transfer.
                </>
              )}
            </p>
          </PageSection>
          {result && (
            <PageSection
              title="Result"
              action={
                <div className="flex items-center gap-2">
                  <Badge variant="status" state={result.is_error ? "danger" : "success"}>
                    {result.is_error
                      ? String((result.result.error as { code?: string })?.code ?? "error")
                      : "ok"}
                  </Badge>
                  <span className="text-2xs text-foreground-400">{result.ms} ms</span>
                  {meta.invocation_id && (
                    <Link
                      to="/invocations/$id"
                      params={{ id: meta.invocation_id }}
                      className="text-2xs text-brand-sky hover:underline"
                    >
                      audit entry
                    </Link>
                  )}
                </div>
              }
            >
              <JsonViewer value={result.result} maxHeightClass="max-h-[32rem]" />
            </PageSection>
          )}
        </div>
      </div>
    </PageLayout>
  );
}
