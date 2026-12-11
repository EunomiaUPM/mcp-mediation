package conformance

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
)

// TestT_RF_01_InitializeAdvertisesToolsAndResources: initialize announces tools and resources capabilities.
func TestT_RF_01_InitializeAdvertisesToolsAndResources(t *testing.T) {
	e := newEnv(t)
	init := e.cs.InitializeResult()
	if init.Capabilities.Tools == nil || init.Capabilities.Resources == nil || init.ServerInfo.Name == "" || init.Instructions == "" {
		t.Fatalf("initialize result: %+v", init)
	}
}

// TestT_RF_02_StreamableHTTPRequiresBearer: the HTTP transport rejects calls without a token and serves them with one.
func TestT_RF_02_StreamableHTTPRequiresBearer(t *testing.T) {
	e := newEnv(t, with("server.http.auth.tokens", []string{"conf-token"}))
	h, err := e.app.MCP.HTTPHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without token: %d", resp.StatusCode)
	}
	transport := &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerRT("conf-token")}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "h", Version: "1"}, nil).Connect(bg, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(bg, nil)
	if err != nil || len(tools.Tools) != len(config.ToolNames) {
		t.Fatalf("tools over HTTP: %v", err)
	}
}

type bearerRT string

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// TestT_RNF_09_HTTPBodyLimit: oversized HTTP requests are refused before reaching the MCP layer.
func TestT_RNF_09_HTTPBodyLimit(t *testing.T) {
	e := newEnv(t, with("server.http.auth.tokens", []string{"conf-token"}), with("server.http.max_body_bytes", 1024))
	h, _ := e.app.MCP.HTTPHandler()
	srv := httptest.NewServer(h)
	defer srv.Close()
	big := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"pad":"` + strings.Repeat("x", 4096) + `"}}`
	req, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewBufferString(big))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer conf-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 400 {
		t.Fatalf("oversized body accepted: %d %s", resp.StatusCode, b)
	}
}

// TestT_RF_03_ToolsPublishSchemasAndAnnotations: every tool has title, description, input and output schema, annotations.
func TestT_RF_03_ToolsPublishSchemasAndAnnotations(t *testing.T) {
	e := newEnv(t)
	res, _ := e.cs.ListTools(bg, nil)
	for _, tl := range res.Tools {
		if tl.Title == "" && (tl.Annotations == nil || tl.Annotations.Title == "") {
			t.Errorf("%s: no title", tl.Name)
		}
		if tl.Description == "" || tl.InputSchema == nil || tl.OutputSchema == nil || tl.Annotations == nil {
			t.Errorf("%s: incomplete definition", tl.Name)
		}
	}
}

// TestT_RF_04_StructuredContentAndTextMatch: results come as structuredContent plus the same JSON as text.
func TestT_RF_04_StructuredContentAndTextMatch(t *testing.T) {
	e := newEnv(t)
	r := e.mustOK("list_datasets", map[string]any{"provider": "provider-a"})
	tc, ok := r.raw.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatal("no text block")
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(tc.Text), &fromText); err != nil {
		t.Fatalf("text block is not JSON: %v", err)
	}
	a, _ := json.Marshal(fromText)
	b, _ := json.Marshal(r.body)
	if string(a) != string(b) {
		t.Fatal("text and structuredContent differ")
	}
}

// TestT_RF_05_BusinessErrorsAreToolResults: failures are isError results with code, message and retryable.
func TestT_RF_05_BusinessErrorsAreToolResults(t *testing.T) {
	e := newEnv(t)
	r := e.call("get_dataset_metadata", map[string]any{"provider": "provider-a", "dataset_id": "urn:dataset:nope"})
	if !r.isErr || r.code() != "not_found" {
		t.Fatalf("%v", r.body)
	}
	errObj := r.body["error"].(map[string]any)
	if _, ok := errObj["retryable"]; !ok || errObj["message"] == "" {
		t.Fatalf("error object incomplete: %v", errObj)
	}
	if meta, _ := r.body["meta"].(map[string]any); meta["invocation_id"] == nil {
		t.Fatal("error lacks meta.invocation_id")
	}
}

// TestT_RF_10_ClosedToolList: exactly the eleven tools of the design are offered.
func TestT_RF_10_ClosedToolList(t *testing.T) {
	e := newEnv(t)
	res, _ := e.cs.ListTools(bg, nil)
	var got []string
	for _, tl := range res.Tools {
		got = append(got, tl.Name)
	}
	want := slices.Clone(config.ToolNames)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(want) != 11 {
		t.Fatalf("got %v", got)
	}
	if r := e.call("delete_everything", map[string]any{}); !r.isErr {
		t.Fatal("unknown tool callable")
	}
}

// TestT_RF_11_DisabledToolsAreHidden: tools turned off in config are neither listed nor callable.
func TestT_RF_11_DisabledToolsAreHidden(t *testing.T) {
	e := newEnv(t, with("tools.enabled.negotiate_access", false), with("tools.enabled.start_transfer", false))
	res, _ := e.cs.ListTools(bg, nil)
	for _, tl := range res.Tools {
		if tl.Name == "negotiate_access" || tl.Name == "start_transfer" {
			t.Fatalf("%s listed", tl.Name)
		}
	}
	if r := e.call("negotiate_access", map[string]any{"dataset_id": "urn:dataset:weather"}); !r.isErr {
		t.Fatal("disabled tool callable")
	}
}

// TestT_RF_19_ReadOnlyResources: status and recent invocations are readable as MCP resources.
func TestT_RF_19_ReadOnlyResources(t *testing.T) {
	e := newEnv(t)
	e.mustOK("connector_status", nil)
	res, err := e.cs.ListResources(bg, nil)
	if err != nil || len(res.Resources) < 2 {
		t.Fatalf("resources: %v", err)
	}
	r, err := e.cs.ReadResource(bg, &mcp.ReadResourceParams{URI: "dsagent://status"})
	if err != nil || !strings.Contains(r.Contents[0].Text, `"UP"`) {
		t.Fatalf("status resource: %v", err)
	}
	r, err = e.cs.ReadResource(bg, &mcp.ReadResourceParams{URI: "dsagent://invocations/recent"})
	if err != nil || !strings.Contains(r.Contents[0].Text, "connector_status") {
		t.Fatalf("recent resource: %v", err)
	}
}
