// Package mcpserver exposes the closed tool list over MCP (stdio or Streamable HTTP).
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oklog/ulid/v2"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/time/rate"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/core"
	"github.com/eunomia-upm/mcp-dsagent/internal/store"
	"github.com/eunomia-upm/mcp-dsagent/internal/telemetry"
)

const instructions = `Gateway to a Dataspace Protocol connector (Eunomia ds-agent). The connector handles identity, ` +
	`contracts and transfers; these tools only expose safe intents. Typical order: list_providers -> list_datasets -> ` +
	`get_dataset_metadata -> query_data_service (it negotiates the contract and opens the http+pull transfer ` +
	`automatically when needed). Contracts are approved by the provider at its own pace: a "pending" status means ` +
	`call again later. Use connector_status when something fails.`

type Deps struct {
	Config      *config.Config
	Telemetry   *telemetry.Telemetry
	Monitor     *core.StatusMonitor
	Peers       *core.Peers
	Discovery   *core.Discovery
	Contracting *core.Contracting
	Access      *core.Access
	Store       core.Store
	Writer      *store.Writer
	Version     string
}

type Server struct {
	Deps
	cfg       *config.Config
	tel       *telemetry.Telemetry
	monitor   *core.StatusMonitor
	writer    *store.Writer
	log       *slog.Logger
	mcp       *mcp.Server
	limiter   *rate.Limiter
	transport string
	stdioID   string
	toolNames []string
	recent    *ring
}

func New(d Deps) *Server {
	s := &Server{Deps: d, cfg: d.Config, tel: d.Telemetry, monitor: d.Monitor, writer: d.Writer,
		log: d.Telemetry.Log, transport: d.Config.Server.Transport, stdioID: "stdio-" + ulid.Make().String(),
		recent: &ring{max: 200}}
	rps := d.Config.Tools.RateLimit.GlobalRPS
	if rps <= 0 {
		s.limiter = rate.NewLimiter(rate.Inf, 0)
	} else {
		s.limiter = rate.NewLimiter(rate.Limit(rps), max(d.Config.Tools.RateLimit.Burst, 1))
	}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: d.Config.Server.Name, Title: "ds-agent MCP mediation",
		Version: d.Version + "+schema." + d.Config.Tools.SchemaVersion}, &mcp.ServerOptions{
		Instructions:       instructions,
		Logger:             s.log.With("component", "mcp-sdk"),
		KeepAlive:          keepAlive(d.Config.Server.Transport),
		SubscribeHandler:   func(context.Context, *mcp.SubscribeRequest) error { return nil },
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
		InitializedHandler: func(ctx context.Context, req *mcp.InitializedRequest) {
			s.tel.Metrics.SessionsActive.Add(ctx, 1, metric.WithAttributes(attribute.String("transport", s.transport)))
			if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
				s.log.Info("mcp session started", "client", p.ClientInfo.Name, "client_version", p.ClientInfo.Version)
			}
		},
	})
	s.registerTools()
	s.registerResources()
	s.registerApps()
	d.Monitor.OnTransition(func(core.StateTransition, core.ConnectorStatus) {
		_ = s.mcp.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{URI: "dsagent://status"})
	})
	return s
}

// keepAlive pings HTTP clients to drop dead sessions. A stdio session lives as long as the process: it ends when
// the client closes stdin, so pinging it only cuts sessions whose client is slow or is a person at a terminal.
func keepAlive(transport string) time.Duration {
	if transport == "http" {
		return 30 * time.Second
	}
	return 0
}

// MCP gives access to the underlying SDK server (tests, in-memory transports).
func (s *Server) MCP() *mcp.Server { return s.mcp }

// ToolNames lists the registered tools in order.
func (s *Server) ToolNames() []string { return slices.Clone(s.toolNames) }

// Recent returns the last invocations handled by this process.
func (s *Server) Recent(n int) []core.Invocation { return s.recent.last(n) }

type session struct{ id, client, version string }

func (s *Server) sessionInfo(req *mcp.CallToolRequest) session {
	out := session{id: s.stdioID}
	if req == nil || req.Session == nil {
		return out
	}
	if id := req.Session.ID(); id != "" {
		out.id = id
	}
	if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
		out.client, out.version = p.ClientInfo.Name, p.ClientInfo.Version
	}
	return out
}

// RunStdio serves one client over stdin/stdout until it disconnects or ctx ends.
func (s *Server) RunStdio(ctx context.Context) error {
	err := s.mcp.Run(ctx, &mcp.StdioTransport{})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// HTTPHandler is the Streamable HTTP endpoint wrapped with inbound auth, origin checks and a body limit.
func (s *Server) HTTPHandler() (http.Handler, error) {
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp },
		&mcp.StreamableHTTPOptions{Logger: s.log.With("component", "mcp-http")})
	auth, err := newInboundAuth(s.cfg.Server.HTTP.Auth, s.cfg.Server.HTTP.Insecure)
	if err != nil {
		return nil, err
	}
	hc := s.cfg.Server.HTTP
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && !originAllowed(o, hc.AllowedOrigins) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if err := auth.check(r); err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mcp-dsagent"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if hc.MaxBodyBytes > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, hc.MaxBodyBytes)
		}
		h.ServeHTTP(w, r)
	})
	return otelhttp.NewHandler(handler, "mcp.http"), nil
}

func originAllowed(origin string, allowed []string) bool {
	if strings.HasPrefix(origin, "http://localhost") || strings.HasPrefix(origin, "http://127.0.0.1") {
		return true
	}
	return slices.Contains(allowed, origin) || slices.Contains(allowed, "*")
}

func (s *Server) registerResources() {
	s.mcp.AddResource(&mcp.Resource{URI: "dsagent://status", Name: "connector-status", MIMEType: "application/json",
		Description: "Connection state with the ds-agent; notifies resources/updated on every transition"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			b, _ := json.MarshalIndent(s.monitor.Current(), "", "  ")
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI,
				MIMEType: "application/json", Text: string(b)}}}, nil
		})
	s.mcp.AddResource(&mcp.Resource{URI: "dsagent://invocations/recent", Name: "recent-invocations",
		MIMEType: "application/json", Description: "Last 50 tool invocations of this session (no arguments)"},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			sid := s.stdioID
			if req.Session != nil && req.Session.ID() != "" {
				sid = req.Session.ID()
			}
			var out []map[string]any
			for _, inv := range s.recent.last(200) {
				if inv.SessionID != sid {
					continue
				}
				out = append(out, map[string]any{"id": inv.ID, "tool": inv.Tool, "status": inv.Status,
					"error_code": inv.ErrorCode, "summary": inv.ResultSummary, "duration_ms": inv.DurationMS,
					"started_at": inv.StartedAt})
				if len(out) == 50 {
					break
				}
			}
			b, _ := json.MarshalIndent(out, "", "  ")
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI,
				MIMEType: "application/json", Text: string(b)}}}, nil
		})
}

// ring keeps the latest finished invocations in memory, newest first.
type ring struct {
	mu    sync.Mutex
	max   int
	items []core.Invocation
}

func (r *ring) add(inv core.Invocation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append([]core.Invocation{inv}, r.items...)
	if len(r.items) > r.max {
		r.items = r.items[:r.max]
	}
}

func (r *ring) last(n int) []core.Invocation {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > len(r.items) {
		n = len(r.items)
	}
	return slices.Clone(r.items[:n])
}
