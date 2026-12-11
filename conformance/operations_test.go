package conformance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"go.opentelemetry.io/otel"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/core"
	"github.com/eunomia-upm/mcp-dsagent/internal/eval"
	"github.com/eunomia-upm/mcp-dsagent/internal/fakeagent"
)

// TestT_RF_21_EnvOverridesFile: every key can be overridden by MCPDS_* variables, peers included.
func TestT_RF_21_EnvOverridesFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "config.yaml")
	_ = os.WriteFile(f, []byte("connector:\n  base_url: http://file:1\n  auth:\n    mode: none\n"), 0o600)
	t.Setenv("MCPDS_CONNECTOR_BASE_URL", "http://env:2")
	t.Setenv("MCPDS_ORCHESTRATION_MAX_WAIT", "45s")
	cfg, err := config.Load(viper.New(), f)
	if err != nil || cfg.Connector.BaseURL != "http://env:2" || cfg.Orchestration.MaxWait != 45*time.Second {
		t.Fatalf("%v %+v", err, cfg.Connector)
	}
}

// TestT_RF_22_StaticTokenAuthenticatesAndWrongTokenIsUnauthorized: static credentials work; bad ones yield UNAUTHORIZED.
func TestT_RF_22_StaticTokenAuthenticatesAndWrongTokenIsUnauthorized(t *testing.T) {
	good := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.Token = "agent-secret" }),
		with("connector.auth.mode", "static"), with("connector.auth.token", "agent-secret"))
	if r := good.mustOK("connector_status", nil); r.str("state") != "UP" {
		t.Fatalf("good token: %v", r.body)
	}
	bad := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.Token = "agent-secret" }),
		with("connector.auth.mode", "static"), with("connector.auth.token", "wrong"))
	if r := bad.mustOK("connector_status", nil); r.str("state") != "UNAUTHORIZED" {
		t.Fatalf("bad token: %v", r.body)
	}
	if r := bad.call("list_datasets", nil); r.code() != "connector_unauthorized" {
		t.Fatalf("gate: %v", r.body)
	}
}

// TestT_RF_23_ProberTracksHealth: the prober moves to DOWN when /health fails and back to UP when it recovers.
func TestT_RF_23_ProberTracksHealth(t *testing.T) {
	e := newEnv(t)
	e.agent.SetHealthy(false)
	if r := e.mustOK("connector_status", map[string]any{"refresh": true}); r.str("state") != "DOWN" {
		t.Fatalf("%v", r.body)
	}
	e.agent.SetHealthy(true)
	if r := e.mustOK("connector_status", map[string]any{"refresh": true}); r.str("state") != "UP" {
		t.Fatalf("%v", r.body)
	}
}

// TestT_RF_24_TransitionsArePersistedWithCause: each connector transition is stored with its cause.
func TestT_RF_24_TransitionsArePersistedWithCause(t *testing.T) {
	e := newEnv(t)
	e.agent.SetHealthy(false)
	e.mustOK("connector_status", map[string]any{"refresh": true})
	e.agent.SetHealthy(true)
	e.mustOK("connector_status", map[string]any{"refresh": true})
	tr, err := e.app.Store.RecentTransitions(bg, 10)
	if err != nil || len(tr) < 3 {
		t.Fatalf("%v %+v", err, tr)
	}
	for _, x := range tr {
		if x.Cause == "" || x.To == "" {
			t.Fatalf("transition without cause: %+v", x)
		}
	}
}

// TestT_RF_25_ToolsFailFastWhenDown: while DOWN, tools answer connector_unavailable without calling the ds-agent.
func TestT_RF_25_ToolsFailFastWhenDown(t *testing.T) {
	e := newEnv(t)
	e.agent.SetHealthy(false)
	e.mustOK("connector_status", map[string]any{"refresh": true})
	before := e.agent.Calls()
	r := e.call("list_datasets", nil)
	if r.code() != "connector_unavailable" || r.body["error"].(map[string]any)["retryable"] != true {
		t.Fatalf("%v", r.body)
	}
	if e.agent.Calls() != before {
		t.Fatal("the ds-agent was called while DOWN")
	}
}

// TestT_RF_30_InvocationsAreRecordedWithSanitizedArgs: each call is stored with status, duration, hash and redacted args.
func TestT_RF_30_InvocationsAreRecordedWithSanitizedArgs(t *testing.T) {
	e := newEnv(t)
	r := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic,
		"params": map[string]any{"region": "EU", "api_token": "leak-me"}})
	e.flush()
	inv, calls, err := e.app.Store.GetInvocation(bg, r.body["meta"].(map[string]any)["invocation_id"].(string))
	if err != nil || inv == nil {
		t.Fatalf("not stored: %v", err)
	}
	if inv.Status != "ok" || inv.ArgsHash == "" || inv.FinishedAt == nil || inv.ClientName != "conformance" {
		t.Fatalf("%+v", inv)
	}
	if strings.Contains(inv.ArgsJSON, "leak-me") || !strings.Contains(inv.ArgsJSON, "region") {
		t.Fatalf("args not sanitized: %s", inv.ArgsJSON)
	}
	// TestT_RF_31: the upstream calls of that invocation are linked to it.
	if len(calls) < 6 {
		t.Fatalf("only %d upstream calls recorded", len(calls))
	}
}

// TestT_RF_31_UpstreamCallsUseRouteTemplates: recorded upstream calls carry templates, never concrete ids or tokens.
func TestT_RF_31_UpstreamCallsUseRouteTemplates(t *testing.T) {
	e := newEnv(t)
	r := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	e.flush()
	_, calls, _ := e.app.Store.GetInvocation(bg, r.body["meta"].(map[string]any)["invocation_id"].(string))
	for _, c := range calls {
		if strings.Contains(c.Route, "urn:") || c.Method == "" || c.StatusCode == 0 {
			t.Errorf("bad upstream record: %+v", c)
		}
	}
}

// TestT_RF_32_OperationsAreTrackedWithInitiator: negotiations and transfers started by the MCP are stored with their state.
func TestT_RF_32_OperationsAreTrackedWithInitiator(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	ops, err := e.app.Store.ListOperations(bg, core.OperationFilter{Limit: 10})
	if err != nil || len(ops) != 2 {
		t.Fatalf("%v %+v", err, ops)
	}
	kinds := map[string]core.Operation{}
	for _, o := range ops {
		kinds[o.Kind] = o
		if o.Initiator != "mcp" {
			t.Errorf("initiator %q", o.Initiator)
		}
	}
	if kinds[core.OpNegotiation].State != core.NegFinalized || kinds[core.OpTransfer].ID != q.str("transfer_id") {
		t.Fatalf("%+v", kinds)
	}
}

// TestT_RF_34_RetentionPurgesOldRows: the purge removes invocations older than the retention window.
func TestT_RF_34_RetentionPurgesOldRows(t *testing.T) {
	e := newEnv(t)
	e.mustOK("list_providers", nil)
	e.flush()
	n, err := e.app.Store.Purge(bg, time.Now().Add(time.Hour), time.Now().Add(time.Hour))
	if err != nil || n == 0 {
		t.Fatalf("purged %d (%v)", n, err)
	}
	if list, _ := e.app.Store.ListInvocations(bg, core.InvocationFilter{Limit: 10}); len(list) != 0 {
		t.Fatal("rows survived the purge")
	}
}

// TestT_RF_40_AdminAPI: health, readiness, metrics and protected admin views are served.
func TestT_RF_40_AdminAPI(t *testing.T) {
	e := newEnv(t, with("admin.token", "adm"), with("admin.public_probes", true))
	e.mustOK("list_providers", nil)
	e.flush()
	srv := httptest.NewServer(e.adminHandler())
	defer srv.Close()
	get := func(path, tok string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b strings.Builder
		buf := make([]byte, 1<<16)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return resp.StatusCode, b.String()
	}
	for _, p := range []string{"/healthz", "/readyz", "/metrics"} {
		if code, _ := get(p, ""); code != 200 {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _ := get("/admin/status", ""); code != 401 {
		t.Errorf("admin without token: %d", code)
	}
	for _, p := range []string{"/admin/status", "/admin/invocations", "/admin/operations", "/admin/tools"} {
		if code, body := get(p, "adm"); code != 200 || !json.Valid([]byte(body)) {
			t.Errorf("%s: %d", p, code)
		}
	}
	// TestT_RNF_06: metrics carry tool invocations and the connector state.
	_, m := get("/metrics", "")
	for _, name := range []string{"mcpds_tool_invocations_total", "mcpds_connector_state", "mcpds_upstream_requests_total"} {
		if !strings.Contains(m, name) {
			t.Errorf("metric %s missing", name)
		}
	}
}

// TestT_RNF_06_MetricsExposed: Prometheus metrics include invocations, latency, upstream calls and connector state.
func TestT_RNF_06_MetricsExposed(t *testing.T) {
	e := newEnv(t)
	e.mustOK("list_datasets", nil)
	srv := httptest.NewServer(e.adminHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 1<<16)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	if !regexp.MustCompile(`mcpds_tool_invocations_total\{[^}]*status="ok"[^}]*tool="list_datasets"`).MatchString(sb.String()) {
		t.Error("no ok invocation counted for list_datasets")
	}
	for _, name := range []string{"mcpds_tool_duration_seconds_bucket",
		"mcpds_upstream_duration_seconds", `mcpds_connector_state{state="UP"} 1`} {
		if !strings.Contains(sb.String(), name) {
			t.Errorf("missing %s", name)
		}
	}
}

// TestT_RNF_04_TraceparentReachesTheDsAgent: upstream requests carry the W3C traceparent of the tool span.
func TestT_RNF_04_TraceparentReachesTheDsAgent(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	e := newEnv(t)
	e.mustOK("list_datasets", nil)
	tpHeader := e.agent.LastTraceparent()
	if tpHeader == "" {
		t.Fatal("no traceparent upstream")
	}
	var toolTrace string
	for _, s := range rec.Ended() {
		if strings.Contains(s.Name(), "list_datasets") {
			toolTrace = s.SpanContext().TraceID().String()
		}
	}
	if toolTrace == "" || !strings.Contains(tpHeader, toolTrace) {
		t.Fatalf("traceparent %s not in tool trace %s", tpHeader, toolTrace)
	}
}

// TestT_RNF_05_JSONLogsCarryInvocationID: logs are JSON lines with tool and invocation_id, never on stdout.
func TestT_RNF_05_JSONLogsCarryInvocationID(t *testing.T) {
	e := newEnv(t, with("telemetry.log.level", "info"), with("telemetry.log.format", "json"))
	r := e.mustOK("list_providers", nil)
	id := r.body["meta"].(map[string]any)["invocation_id"].(string)
	b, _ := os.ReadFile(filepath.Join(e.dir, "server.log"))
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["invocation_id"] == id && m["tool"] == "list_providers" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no JSON log line for %s", id)
	}
}

// TestT_RNF_07_SecretsNeverPersisted: connector token and pull token appear neither in the DB nor in logs.
func TestT_RNF_07_SecretsNeverPersisted(t *testing.T) {
	e := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.Token = "agent-secret-xyz" }),
		with("connector.auth.mode", "static"), with("connector.auth.token", "agent-secret-xyz"),
		with("telemetry.log.level", "debug"), with("store.record_args", "full"))
	e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	e.flush()
	e.app.Writer.Close()
	for _, f := range []string{"c.db", "c.db-wal", "server.log"} {
		b, _ := os.ReadFile(filepath.Join(e.dir, f))
		if strings.Contains(string(b), "agent-secret-xyz") || strings.Contains(string(b), "pull-token-") {
			t.Errorf("secret found in %s", f)
		}
	}
}

// TestT_RNF_08_InvalidInputNeverReachesTheDsAgent: malformed ids, traversal paths, CR/LF and bad params are rejected locally.
func TestT_RNF_08_InvalidInputNeverReachesTheDsAgent(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"get_dataset_metadata", map[string]any{"dataset_id": "dataset-1"}},
		{"get_dataset_metadata", map[string]any{"dataset_id": "urn:dataset:1\r\nX-Evil: 1"}},
		{"query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "path": "../admin"}},
		{"query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "path": "http://169.254.169.254/"}},
		{"query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "params": map[string]any{"a b": "x"}}},
		{"list_datasets", map[string]any{"limit": 100000}},
		{"stop_transfer", map[string]any{"transfer_id": "urn:transfer-process:1", "mode": "explode"}},
	}
	before := e.agent.Calls()
	for _, c := range cases {
		if r := e.call(c.tool, c.args); !r.isErr {
			t.Errorf("%s %v accepted", c.tool, c.args)
		}
	}
	if e.agent.Calls() != before {
		t.Fatalf("%d invalid calls reached the ds-agent", e.agent.Calls()-before)
	}
}

// TestT_RNF_11_RateLimit: calls beyond the token bucket get rate_limited.
func TestT_RNF_11_RateLimit(t *testing.T) {
	e := newEnv(t, with("tools.rate_limit.global_rps", 0.01), with("tools.rate_limit.burst", 3))
	limited := 0
	for range 6 {
		if e.call("connector_status", nil).code() == "rate_limited" {
			limited++
		}
	}
	if limited != 3 {
		t.Fatalf("limited %d of 6", limited)
	}
}

// TestT_RNF_12_LargeResultsAreTruncated: results above max_result_bytes are cut and flagged.
func TestT_RNF_12_LargeResultsAreTruncated(t *testing.T) {
	e := newEnv(t, with("tools.max_result_bytes", 8192))
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "path": "large"})
	b, _ := json.Marshal(q.body)
	if q.body["meta"].(map[string]any)["truncated"] != true || len(b) > 9000 {
		t.Fatalf("size %d meta %v", len(b), q.body["meta"])
	}
}

// TestT_RNF_13_OwnOverheadIsSmall: p95 of a cached discovery call stays under 20 ms end to end in process.
func TestT_RNF_13_OwnOverheadIsSmall(t *testing.T) {
	e := newEnv(t)
	e.mustOK("list_datasets", nil)
	var d []time.Duration
	for range 60 {
		start := time.Now()
		e.mustOK("list_datasets", map[string]any{"limit": 5})
		d = append(d, time.Since(start))
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	if p95 := d[len(d)*95/100]; p95 > 20*time.Millisecond {
		t.Fatalf("p95 %s", p95)
	}
}

// TestT_RNF_15_EvaluationPassesAgainstFake: the deterministic evaluation (paper §VI) passes in one call.
func TestT_RNF_15_EvaluationPassesAgainstFake(t *testing.T) {
	e := newEnv(t, with("server.http.auth.tokens", []string{"eval"}))
	h, _ := e.app.MCP.HTTPHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	var out strings.Builder
	ctx, cancel := context.WithTimeout(bg, time.Minute)
	defer cancel()
	rep, err := eval.Run(ctx, eval.Options{Endpoint: srv.URL, Token: "eval", Provider: "provider-a",
		DatasetID: fakeagent.DatasetWeather, WaitSeconds: 30, Out: &out})
	if err != nil || !rep.Passed {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

// TestT_RNF_03_CoreHasNoInfrastructureImports: the core imports no HTTP, MCP, SQL, OTel or config packages.
func TestT_RNF_03_CoreHasNoInfrastructureImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", `{{join .Imports "\n"}}`, "../internal/core").Output()
	if err != nil {
		t.Skip("go list unavailable")
	}
	for _, imp := range strings.Split(string(out), "\n") {
		for _, banned := range []string{"net/http", "database/sql", "modelcontextprotocol", "opentelemetry", "viper", "internal/"} {
			if strings.Contains(imp, banned) {
				t.Errorf("core imports %s", imp)
			}
		}
	}
}

// TestT_RF_40_ConsoleCallsAreAudited: tools run from the admin console go through validation and the audit trail.
func TestT_RF_40_ConsoleCallsAreAudited(t *testing.T) {
	e := newEnv(t, with("admin.token", "adm"))
	srv := httptest.NewServer(e.adminHandler())
	defer srv.Close()
	post := func(tool, body string) map[string]any {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/tools/"+tool+"/call", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer adm")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	if out := post("list_datasets", `{"provider":"provider-a"}`); out["is_error"] != false {
		t.Fatalf("%v", out)
	}
	if out := post("get_dataset_metadata", `{"dataset_id":"bad"}`); out["is_error"] != true {
		t.Fatalf("validation skipped: %v", out)
	} else if out == nil {
		t.Fatal("no body")
	}
	e.flush()
	list, _ := e.app.Store.ListInvocations(bg, core.InvocationFilter{Limit: 10})
	if len(list) != 1 || list[0].ClientName != "mcp-dsagent-console" || list[0].Tool != "list_datasets" {
		t.Fatalf("%+v", list)
	}
}

// TestT_RF_40_ConsoleSharesMCPPort: under http the console and admin API share the MCP listener, each with its own token.
func TestT_RF_40_ConsoleSharesMCPPort(t *testing.T) {
	e := newEnv(t, with("server.transport", "http"), with("server.http.auth.tokens", []string{"mcp-token"}), with("admin.enabled", true),
		with("admin.token", "adm"))
	h, err := e.app.HTTPHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	status := func(method, path, tok string) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, c := range []struct {
		method, path, tok string
		want              int
	}{
		{"GET", "/healthz", "", 200},
		{"GET", "/admin/status", "", 401},
		{"GET", "/admin/status", "mcp-token", 401},
		{"GET", "/admin/status", "adm", 200},
		{"POST", "/mcp", "", 401},
		{"POST", "/mcp", "adm", 401},
		{"POST", "/mcp/", "", 401},
		{"POST", "/mcp/x", "mcp-token", 404},
	} {
		if got := status(c.method, c.path, c.tok); got != c.want {
			t.Errorf("%s %s with %q: %d, want %d", c.method, c.path, c.tok, got, c.want)
		}
	}
	// The trailing-slash form reaches the same MCP endpoint.
	for _, path := range []string{"/mcp", "/mcp/"} {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer mcp-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Mcp-Session-Id") == "" {
			t.Errorf("initialize on %s: %d, session %q", path, resp.StatusCode, resp.Header.Get("Mcp-Session-Id"))
		}
	}
	if e.app.Config.AdminAddr() != "" {
		t.Fatalf("no separate admin listener expected, got %q", e.app.Config.AdminAddr())
	}
}
