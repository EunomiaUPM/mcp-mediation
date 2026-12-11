// Package conformance checks the requirements of docs/01-requisitos.md end to end: the whole server, built as in
// production, talks MCP in memory to a test client and HTTP to a stateful fake ds-agent. Test names carry the
// requirement id (TestT_RF_14_...) so that conformance/trace can build TRACEABILITY.md.
package conformance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/viper"

	"github.com/eunomia-upm/mcp-dsagent/internal/app"
	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/fakeagent"
)

var bg = context.Background()

type env struct {
	t     *testing.T
	agent *fakeagent.Agent
	url   string
	app   *app.App
	cs    *mcp.ClientSession
	dir   string
}

type opt func(v *viper.Viper, o *fakeagent.Options)

func with(key string, val any) opt {
	return func(v *viper.Viper, _ *fakeagent.Options) { v.Set(key, val) }
}

func agentOpts(f func(o *fakeagent.Options)) opt {
	return func(_ *viper.Viper, o *fakeagent.Options) { f(o) }
}

// newEnv builds the server against a fresh fake ds-agent and connects an MCP client in memory.
func newEnv(t *testing.T, opts ...opt) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir()}
	v := viper.New()
	fo := fakeagent.Options{}
	for _, o := range opts {
		o(v, &fo)
	}
	e.agent = fakeagent.New(fo)
	srv := httptest.NewServer(e.agent.Handler())
	t.Cleanup(srv.Close)
	e.url = srv.URL
	defaults := map[string]any{
		"connector.base_url":                srv.URL,
		"connector.peers":                   `[{"alias":"provider-a","did":"` + fakeagent.ProviderDID + `","url":"http://provider.fake:1200"}]`,
		"connector.dataplane_allowed_hosts": []string{},
		"connector.probe.failures_to_down":  1,
		"negotiation.poll_initial":          "5ms",
		"negotiation.poll_max":              "20ms",
		"store.dsn":                         "file:" + filepath.Join(e.dir, "c.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
		"admin.enabled":                     false,
		"telemetry.log.level":               "error",
		"telemetry.log.output":              filepath.Join(e.dir, "server.log"),
		"tools.rate_limit.global_rps":       1000,
		"tools.rate_limit.burst":            1000,
	}
	for k, val := range defaults {
		if !v.IsSet(k) {
			v.Set(k, val)
		}
	}
	cfg, err := config.Load(v, "")
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if fo.Token != "" && cfg.Connector.Auth.Mode == "static" && cfg.Connector.Auth.Token == "" {
		cfg.Connector.Auth.Token = fo.Token
	}
	a, err := app.Build(bg, cfg, "conformance")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	e.app = a
	a.Monitor.ProbeNow(bg, "startup")
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = a.MCP.MCP().Run(bg, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "conformance", Version: "1"}, nil).Connect(bg, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.cs = cs
	t.Cleanup(func() {
		cs.Close()
		ctx, cancel := context.WithTimeout(bg, 5*time.Second)
		defer cancel()
		a.Close(ctx)
	})
	return e
}

// result is a decoded tool result.
type result struct {
	raw   *mcp.CallToolResult
	body  map[string]any
	isErr bool
}

func (r result) code() string {
	e, _ := r.body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (r result) str(k string) string { s, _ := r.body[k].(string); return s }

func (r result) list(k string) []any { l, _ := r.body[k].([]any); return l }

func (e *env) call(tool string, args map[string]any) result {
	e.t.Helper()
	res, err := e.cs.CallTool(bg, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return result{isErr: true, body: map[string]any{"error": map[string]any{"code": "protocol", "message": err.Error()}}}
	}
	out := result{raw: res, isErr: res.IsError}
	if res.IsError {
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(*mcp.TextContent); ok {
				_ = json.Unmarshal([]byte(tc.Text), &out.body)
			}
		}
		return out
	}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out.body)
	return out
}

func (e *env) mustOK(tool string, args map[string]any) result {
	e.t.Helper()
	r := e.call(tool, args)
	if r.isErr {
		e.t.Fatalf("%s(%v) failed: %v", tool, args, r.body)
	}
	return r
}

// flush waits for the async audit writer.
func (e *env) flush() {
	time.Sleep(350 * time.Millisecond)
}

func (e *env) adminHandler() http.Handler { return e.app.Admin.Handler() }
