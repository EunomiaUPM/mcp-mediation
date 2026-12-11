package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oklog/ulid/v2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// toolSpec describes one tool of the closed list.
type toolSpec struct {
	Name        string
	Title       string
	Description string
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	// NeedsConnector gates the call on the connector state.
	NeedsConnector bool
	Timeout        time.Duration
	// Tweak adds constraints the struct inference cannot express (enums, bounds, patterns).
	Tweak func(in *jsonschema.Schema)
	// UI is the ui:// view MCP Apps hosts render for this tool's results.
	UI string
}

// errorBody is what the LLM sees when a tool fails.
type errorBody struct {
	Error *core.Error `json:"error"`
	Meta  meta        `json:"meta"`
}

type meta struct {
	InvocationID string `json:"invocation_id"`
	TraceID      string `json:"trace_id,omitempty"`
	Truncated    bool   `json:"truncated"`
}

// register adds a tool whose handler runs through the governance and audit pipeline.
func register[In, Out any](s *Server, spec toolSpec, validate func(In) error, fn func(context.Context, In) (Out, error)) {
	if !s.cfg.ToolEnabled(spec.Name) {
		s.log.Info("tool disabled by allowlist", "tool", spec.Name)
		return
	}
	inSchema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s: input schema: %v", spec.Name, err))
	}
	if spec.Tweak != nil {
		spec.Tweak(inSchema)
	}
	outSchema, err := jsonschema.For[Out](nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s: output schema: %v", spec.Name, err))
	}
	// The envelope adds meta; extra fields are tolerated so that truncation never breaks validation.
	outSchema.AdditionalProperties = nil
	if outSchema.Properties == nil {
		outSchema.Properties = map[string]*jsonschema.Schema{}
	}
	outSchema.Properties["meta"] = &jsonschema.Schema{Type: "object", Description: "invocation id, trace id and truncation flag"}
	outSchema.Required = nil

	readOnly, destructive, openWorld := spec.ReadOnly, spec.Destructive, true
	tool := &mcp.Tool{
		Name:         spec.Name,
		Title:        spec.Title,
		Description:  spec.Description + " (schema v" + s.cfg.Tools.SchemaVersion + ")",
		InputSchema:  inSchema,
		OutputSchema: outSchema,
		Annotations: &mcp.ToolAnnotations{Title: spec.Title, ReadOnlyHint: readOnly, DestructiveHint: &destructive,
			IdempotentHint: spec.Idempotent, OpenWorldHint: &openWorld},
	}
	if spec.UI != "" && s.cfg.Tools.Apps {
		tool.Meta = uiMeta(spec.UI)
	}
	s.toolNames = append(s.toolNames, spec.Name)

	mcp.AddTool(s.mcp, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, map[string]any, error) {
		return runPipeline(ctx, s, spec, req, in, validate, fn)
	})
}

func runPipeline[In, Out any](ctx context.Context, s *Server, spec toolSpec, req *mcp.CallToolRequest, in In,
	validate func(In) error, fn func(context.Context, In) (Out, error)) (*mcp.CallToolResult, map[string]any, error) {
	start := time.Now()
	id := ulid.Make().String()
	ctx, rec := core.WithInvocation(ctx, id)
	ctx, span := s.tel.Tracer.Start(ctx, "mcp.tool/"+spec.Name, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()

	sess := s.sessionInfo(req)
	state := s.monitor.Current().State
	span.SetAttributes(attribute.String("mcp.tool", spec.Name), attribute.String("mcp.session_id", sess.id),
		attribute.String("mcp.client.name", sess.client), attribute.String("mcpds.invocation_id", id),
		attribute.String("mcpds.connector.state", state))
	traceID := ""
	if sc := span.SpanContext(); sc.IsValid() {
		traceID = sc.TraceID().String()
	}
	argsJSON, argsHash := sanitizeArgs(in, s.cfg.Store.RecordArgs)
	inv := core.Invocation{ID: id, SessionID: sess.id, ClientName: sess.client, ClientVersion: sess.version,
		Transport: s.transport, Tool: spec.Name, ArgsJSON: argsJSON, ArgsHash: argsHash, Status: "running",
		ConnectorState: state, TraceID: traceID, StartedAt: start}
	s.writer.Invocation(inv, nil)

	out, err := func() (Out, error) {
		var zero Out
		if !s.cfg.ToolEnabled(spec.Name) {
			return zero, core.Errf(core.CodeToolDisabled, "tool %s is disabled", spec.Name)
		}
		if !s.limiter.Allow() {
			s.tel.Metrics.RateLimited.Add(ctx, 1, metric.WithAttributes(attribute.String("tool", spec.Name)))
			return zero, core.Errf(core.CodeRateLimited, "too many tool calls, slow down")
		}
		if validate != nil {
			if err := validate(in); err != nil {
				return zero, err
			}
		}
		if spec.NeedsConnector {
			if err := s.monitor.Gate(); err != nil {
				return zero, err
			}
		}
		timeout := spec.Timeout
		if timeout <= 0 {
			timeout = s.cfg.Tools.DefaultTimeout
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return fn(cctx, in)
	}()

	m := meta{InvocationID: id, TraceID: traceID}
	var (
		res     *mcp.CallToolResult
		payload map[string]any
		size    int
		summary string
	)
	calls := rec.Calls()
	if err != nil {
		e := core.AsError(err)
		s.monitor.ReportFailure(ctx, e)
		if e.Code != core.CodeNeedsDecision && e.Code != core.CodeInvalidArgument {
			span.SetStatus(codes.Error, e.Code)
		}
		span.SetAttributes(attribute.String("error.type", e.Code))
		body, _ := json.Marshal(errorBody{Error: e, Meta: m})
		size = len(body)
		res = &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}
		inv.Status, inv.ErrorCode, inv.ErrorMessage = statusFor(e.Code), e.Code, e.Message
		s.log.LogAttrs(ctx, slog.LevelWarn, "tool failed", slog.String("tool", spec.Name),
			slog.String("code", e.Code), slog.String("error", e.Message))
	} else {
		payload, m.Truncated, size = shape(out, m, s.cfg.Tools.MaxResultBytes)
		summary = summarize(payload)
		inv.Status, inv.ResultSummary = "ok", summary
		if m.Truncated {
			s.tel.Metrics.ToolTruncated.Add(ctx, 1, metric.WithAttributes(attribute.String("tool", spec.Name)))
		}
		span.SetAttributes(attribute.Bool("mcpds.result.truncated", m.Truncated))
	}

	elapsed := time.Since(start)
	now := time.Now()
	inv.FinishedAt, inv.DurationMS = &now, elapsed.Milliseconds()
	inv.ResultBytes, inv.Truncated, inv.UpstreamCount = size, m.Truncated, len(calls)
	s.writer.Invocation(inv, calls)
	s.recent.add(inv)

	attrs := metric.WithAttributes(attribute.String("tool", spec.Name), attribute.String("status", inv.Status),
		attribute.String("error_code", inv.ErrorCode))
	s.tel.Metrics.ToolInvocations.Add(ctx, 1, attrs)
	s.tel.Metrics.ToolDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String("tool", spec.Name), attribute.String("status", inv.Status)))
	s.tel.Metrics.ToolResultBytes.Record(ctx, int64(size), metric.WithAttributes(attribute.String("tool", spec.Name)))
	if err == nil {
		s.log.LogAttrs(ctx, slog.LevelInfo, "tool ok", slog.String("tool", spec.Name), slog.String("summary", summary),
			slog.Int64("duration_ms", inv.DurationMS), slog.Int("upstream_calls", len(calls)))
	}
	return res, payload, nil
}

func statusFor(code string) string {
	switch code {
	case core.CodeToolDisabled, core.CodeRateLimited, core.CodeInvalidArgument, core.CodeConnectorUnavailable,
		core.CodeConnectorUnauthorized:
		return "rejected"
	}
	return "error"
}

// shape turns the output into a map with meta, shrinking the largest arrays until it fits max bytes.
func shape(out any, m meta, max int) (map[string]any, bool, int) {
	b, _ := json.Marshal(out)
	var payload map[string]any
	if err := json.Unmarshal(b, &payload); err != nil || payload == nil {
		payload = map[string]any{"value": json.RawMessage(b)}
	}
	payload["meta"] = m
	b, _ = json.Marshal(payload)
	truncated := false
	for i := 0; len(b) > max && i < 64; i++ {
		if !shrinkLargest(payload) {
			shrinkStrings(payload, 2048)
			b, _ = json.Marshal(payload)
			truncated = true
			break
		}
		truncated = true
		m.Truncated = true
		payload["meta"] = m
		b, _ = json.Marshal(payload)
	}
	if truncated {
		m.Truncated = true
		payload["meta"] = m
		b, _ = json.Marshal(payload)
	}
	return payload, truncated, len(b)
}

// shrinkLargest halves the biggest array found in v (by serialized size); false if none can shrink.
func shrinkLargest(v any) bool {
	// Two passes: find the largest array path, then cut it in place.
	type loc struct {
		parent map[string]any
		key    string
		size   int
	}
	var target *loc
	var find func(x any)
	find = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if arr, ok := val.([]any); ok && len(arr) > 1 {
					b, _ := json.Marshal(arr)
					if target == nil || len(b) > target.size {
						target = &loc{parent: t, key: k, size: len(b)}
					}
				}
				find(val)
			}
		case []any:
			for _, e := range t {
				find(e)
			}
		}
	}
	find(v)
	if target == nil {
		return false
	}
	arr := target.parent[target.key].([]any)
	target.parent[target.key] = arr[:len(arr)/2]
	return true
}

func shrinkStrings(v any, n int) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok && len(s) > n {
				t[k] = s[:n] + "…[truncated]"
			} else {
				shrinkStrings(val, n)
			}
		}
	case []any:
		for i, e := range t {
			if s, ok := e.(string); ok && len(s) > n {
				t[i] = s[:n] + "…[truncated]"
			} else {
				shrinkStrings(e, n)
			}
		}
	}
}

// summarize gives a one-line result description for the audit log.
func summarize(p map[string]any) string {
	var parts []string
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := p[k].(type) {
		case []any:
			parts = append(parts, fmt.Sprintf("%d %s", len(v), k))
		case string:
			if k == "state" || k == "status" {
				parts = append(parts, k+"="+v)
			}
		}
	}
	s := strings.Join(parts, ", ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

var sensitive = []string{"token", "secret", "password", "authorization", "apikey", "api_key", "credential"}

// sanitizeArgs returns stored args (per record_args) and a hash of the canonical args.
func sanitizeArgs(in any, mode string) (string, string) {
	b, _ := json.Marshal(in)
	var m any
	_ = json.Unmarshal(b, &m)
	canon, _ := json.Marshal(m) // map keys are sorted by encoding/json
	sum := sha256.Sum256(canon)
	hash := hex.EncodeToString(sum[:])
	switch mode {
	case "hash_only":
		return "", hash
	case "full":
		return clip(string(canon), 8192), hash
	}
	redact(m)
	out, _ := json.Marshal(m)
	return clip(string(out), 8192), hash
}

func redact(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			lk := strings.ToLower(k)
			hit := false
			for _, s := range sensitive {
				hit = hit || strings.Contains(lk, s)
			}
			if hit {
				t[k] = "[redacted]"
				continue
			}
			if s, ok := val.(string); ok && len(s) > 1024 {
				t[k] = s[:1024] + "…"
				continue
			}
			redact(val)
		}
	case []any:
		for _, e := range t {
			redact(e)
		}
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
