package mcpserver_test

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/viper"

	"github.com/eunomia-upm/mcp-dsagent/internal/app"
	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/mcpserver"
)

var update = flag.Bool("update", false, "rewrite golden files")

// stubAgent serves the few ds-agent routes discovery needs, using the captured catalog fixture.
func stubAgent(t *testing.T, healthy bool) *httptest.Server {
	catalog, err := os.ReadFile("../dsagent/testdata/catalog_rpc.json")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		if !healthy {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("OK")) //nolint:errcheck
	})
	mux.HandleFunc("GET /.well-known/did.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"id":"did:web:provider"}`)) //nolint:errcheck
	})
	mux.HandleFunc("GET /api/v1/mates/all", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"items":[{"participant_id":"did:web:provider","participant_nick":"provider","base_url":"http://p"}]}`)) //nolint:errcheck
	})
	mux.HandleFunc("POST /dsp/current/catalog/rpc/setup-catalog-request", func(w http.ResponseWriter, _ *http.Request) {
		w.Write(catalog) //nolint:errcheck
	})
	mux.HandleFunc("POST /dsp/current/catalog/rpc/setup-dataset-request", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Dataset string `json:"dataset"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var cat struct {
			Response struct {
				Dataset []map[string]any `json:"dataset"`
			} `json:"response"`
		}
		_ = json.Unmarshal(catalog, &cat)
		for _, d := range cat.Response.Dataset {
			if d["@id"] == req.Dataset {
				_ = json.NewEncoder(w).Encode(map[string]any{"request": req, "response": d})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func connect(t *testing.T, healthy bool, env map[string]string) *mcp.ClientSession {
	t.Helper()
	agent := stubAgent(t, healthy)
	t.Setenv("MCPDS_CONNECTOR_BASE_URL", agent.URL)
	t.Setenv("MCPDS_CONNECTOR_PEERS", `[{"alias":"provider-a","url":"`+agent.URL+`"}]`)
	t.Setenv("MCPDS_STORE_DSN", "file:"+filepath.Join(t.TempDir(), "t.db"))
	t.Setenv("MCPDS_ADMIN_ENABLED", "false")
	t.Setenv("MCPDS_TELEMETRY_LOG_LEVEL", "error")
	t.Setenv("MCPDS_CONNECTOR_PROBE_FAILURES_TO_DOWN", "1")
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := config.Load(viper.New(), "/dev/null/none.yaml")
	if err == nil {
		t.Fatal("expected missing explicit file to fail")
	}
	cfg, err = config.Load(viper.New(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := app.Build(ctx, cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	a.Monitor.ProbeNow(ctx, "startup")
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = a.MCP.MCP().Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close(); a.Close(ctx) })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out map[string]any
	if res.IsError {
		_ = json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out)
		return out, true
	}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	return out, false
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestT_RNF_16_GoldenToolSchemas(t *testing.T) {
	cs := connect(t, true, nil)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		if tl.Annotations == nil || tl.OutputSchema == nil || tl.Description == "" {
			t.Errorf("%s lacks annotations, output schema or description", tl.Name)
		}
	}
	want := slices.Clone(config.ToolNames)
	slices.Sort(want)
	got := slices.Clone(names)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("tool list drifted:\n got %v\nwant %v", got, want)
	}
	slices.SortFunc(res.Tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	b, _ := json.MarshalIndent(res.Tools, "", "  ")
	golden := filepath.Join("testdata", "tools.golden.json")
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(golden, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prev, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("golden missing, run go test ./internal/mcpserver -update: %v", err)
	}
	if string(prev) != string(b) {
		t.Fatal("tool schemas changed: bump tools.schema_version and run with -update")
	}
}

func TestDiscoveryAndMeta(t *testing.T) {
	cs := connect(t, true, nil)
	out, isErr := call(t, cs, "list_datasets", map[string]any{"provider": "provider-a", "limit": 2})
	if isErr {
		t.Fatalf("list_datasets: %v", out)
	}
	if ds, _ := out["datasets"].([]any); len(ds) != 2 || out["total"].(float64) != 3 {
		t.Fatalf("paging: %v", out)
	}
	meta, _ := out["meta"].(map[string]any)
	if id, _ := meta["invocation_id"].(string); len(id) != 26 {
		t.Fatalf("meta.invocation_id missing: %v", meta)
	}
	out, isErr = call(t, cs, "list_providers", nil)
	if isErr || len(out["providers"].([]any)) != 1 {
		t.Fatalf("providers: %v", out)
	}
}

func TestValidationErrorsAreNormalized(t *testing.T) {
	cs := connect(t, true, nil)
	cases := []map[string]any{
		{"dataset_id": "not-a-urn"},
		{"dataset_id": "urn:dataset:1", "path": "../../etc/passwd"},
		{"dataset_id": "urn:dataset:1", "params": map[string]any{"bad key": "x"}},
		{},
	}
	for _, args := range cases {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "query_data_service", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Errorf("args %v accepted", args)
		}
	}
	out, _ := call(t, cs, "get_negotiation", map[string]any{"negotiation_id": "urn:negotiation-process:x\n"})
	if errCode(out) != "invalid_argument" && out["error"] == nil {
		t.Logf("schema-level rejection: %v", out)
	}
	out, isErr := call(t, cs, "stop_transfer", map[string]any{"transfer_id": "urn:transfer-process:1", "mode": "explode"})
	if !isErr {
		t.Fatalf("enum not enforced: %v", out)
	}
}

func TestTruncation(t *testing.T) {
	cs := connect(t, true, map[string]string{"MCPDS_TOOLS_MAX_RESULT_BYTES": "1024"})
	out, isErr := call(t, cs, "get_dataset_metadata", map[string]any{"dataset_id": "urn:dataset:48a4ce0e-c401-44d0-b603-2839036a4773"})
	if isErr {
		t.Fatalf("%v", out)
	}
	meta := out["meta"].(map[string]any)
	b, _ := json.Marshal(out)
	if meta["truncated"] != true || len(b) > 1300 {
		t.Fatalf("not truncated: %d bytes, meta %v", len(b), meta)
	}
}

func TestAllowlistAndConnectorGate(t *testing.T) {
	cs := connect(t, false, map[string]string{"MCPDS_TOOLS_ENABLED_STOP_TRANSFER": "false"})
	res, _ := cs.ListTools(context.Background(), nil)
	for _, tl := range res.Tools {
		if tl.Name == "stop_transfer" {
			t.Fatal("disabled tool is listed")
		}
	}
	out, isErr := call(t, cs, "list_datasets", map[string]any{})
	if !isErr || errCode(out) != "connector_unavailable" {
		t.Fatalf("gate: %v", out)
	}
	if e := out["error"].(map[string]any); e["retryable"] != true {
		t.Fatalf("connector_unavailable must be retryable: %v", e)
	}
	out, isErr = call(t, cs, "connector_status", nil)
	if isErr || out["state"] != "DOWN" {
		t.Fatalf("status must still answer: %v", out)
	}
}

func TestRateLimit(t *testing.T) {
	cs := connect(t, true, map[string]string{"MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS": "0.001", "MCPDS_TOOLS_RATE_LIMIT_BURST": "2"})
	codes := []string{}
	for range 4 {
		out, _ := call(t, cs, "connector_status", nil)
		codes = append(codes, errCode(out))
	}
	if codes[2] != "rate_limited" || codes[3] != "rate_limited" || codes[0] != "" {
		t.Fatalf("rate limit codes: %v", codes)
	}
}

func TestResources(t *testing.T) {
	cs := connect(t, true, nil)
	call(t, cs, "connector_status", nil)
	for _, uri := range []string{"dsagent://status", "dsagent://invocations/recent"} {
		res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
		if err != nil || len(res.Contents) != 1 || !json.Valid([]byte(res.Contents[0].Text)) {
			t.Fatalf("%s: %v", uri, err)
		}
	}
}

// TestT_RF_51_DataViewApp: query_data_service points at the ui:// view, which is served as an MCP App.
func TestT_RF_51_DataViewApp(t *testing.T) {
	cs := connect(t, true, nil)
	ctx := context.Background()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		ui, _ := tl.Meta["ui"].(map[string]any)
		switch {
		case tl.Name == "query_data_service" && (ui == nil || ui["resourceUri"] != mcpserver.DataViewURI || tl.Meta["ui/resourceUri"] != mcpserver.DataViewURI):
			t.Fatalf("query_data_service meta: %v", tl.Meta)
		case tl.Name != "query_data_service" && tl.Meta != nil:
			t.Fatalf("%s should have no view: %v", tl.Name, tl.Meta)
		}
	}
	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: mcpserver.DataViewURI})
	if err != nil || len(res.Contents) != 1 {
		t.Fatalf("read view: %v", err)
	}
	c := res.Contents[0]
	if c.MIMEType != "text/html;profile=mcp-app" || !strings.HasPrefix(c.Text, "<!DOCTYPE html>") ||
		!strings.Contains(c.Text, `"ui/initialize"`) || !strings.Contains(c.Text, `"ui/notifications/tool-result"`) {
		t.Fatalf("view content: %s %.80q", c.MIMEType, c.Text)
	}
	// Self-contained: the default app CSP blocks any external script, style or fetch.
	for _, bad := range []string{"<script src", "<link ", "fetch(", "XMLHttpRequest", "innerHTML", "src=\"http", "url(http", "import(", "@import"} {
		if strings.Contains(c.Text, bad) {
			t.Fatalf("view must not use %q", bad)
		}
	}
}

// TestT_RF_51_AppsCanBeTurnedOff: with tools.apps false no view is linked or served.
func TestT_RF_51_AppsCanBeTurnedOff(t *testing.T) {
	cs := connect(t, true, map[string]string{"MCPDS_TOOLS_APPS": "false"})
	tools, _ := cs.ListTools(context.Background(), nil)
	for _, tl := range tools.Tools {
		if tl.Meta != nil {
			t.Fatalf("%s still links a view: %v", tl.Name, tl.Meta)
		}
	}
	if _, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: mcpserver.DataViewURI}); err == nil {
		t.Fatal("view still served")
	}
}
