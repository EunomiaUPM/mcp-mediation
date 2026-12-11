// Package admin serves health, metrics and the audit trail over a local HTTP port.
package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

type Server struct {
	cfg     config.Admin
	store   core.Store
	monitor *core.StatusMonitor
	metrics http.Handler
	tools   func() []string
	extra   map[string]http.Handler
	console Console
	info    map[string]any
}

// Console is the tool bridge used by the GUI; calls go through the regular MCP pipeline.
type Console interface {
	Tools(ctx context.Context) (json.RawMessage, error)
	Call(ctx context.Context, name string, args map[string]any) (json.RawMessage, bool, error)
}

// SetConsole enables tool definitions and "try tool" calls; info is served at /admin/info (already masked).
func (s *Server) SetConsole(c Console, info map[string]any) { s.console, s.info = c, info }

func New(cfg config.Admin, store core.Store, monitor *core.StatusMonitor, metrics http.Handler, tools func() []string) *Server {
	return &Server{cfg: cfg, store: store, monitor: monitor, metrics: metrics, tools: tools, extra: map[string]http.Handler{}}
}

// Mount adds a protected route (e.g. the MCP endpoint or the GUI).
func (s *Server) Mount(pattern string, h http.Handler) { s.extra[pattern] = h }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) }) //nolint:errcheck
	mux.HandleFunc("GET /readyz", s.public(s.ready))
	if s.metrics != nil {
		mux.Handle("GET /metrics", s.public(s.metrics.ServeHTTP))
	}
	mux.HandleFunc("GET /admin/status", s.protect(s.status))
	mux.HandleFunc("GET /admin/invocations", s.protect(s.invocations))
	mux.HandleFunc("GET /admin/invocations/{id}", s.protect(s.invocation))
	mux.HandleFunc("GET /admin/operations", s.protect(s.operations))
	mux.HandleFunc("GET /admin/tools", s.protect(s.toolList))
	mux.HandleFunc("POST /admin/tools/{name}/call", s.protect(s.toolCall))
	mux.HandleFunc("GET /admin/info", s.protect(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, s.info) }))
	mux.HandleFunc("POST /admin/probe", s.protect(func(w http.ResponseWriter, r *http.Request) {
		s.monitor.Refresh(r.Context())
		writeJSON(w, 200, s.monitor.Current())
	}))
	for p, h := range s.extra {
		mux.Handle(p, h)
	}
	return mux
}

func (s *Server) authorized(r *http.Request) bool {
	if s.cfg.Token == "" {
		return true
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.Token)) == 1
}

func (s *Server) protect(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		h(w, r)
	}
}

func (s *Server) public(h http.HandlerFunc) http.HandlerFunc {
	if s.cfg.PublicProbes {
		return h
	}
	return s.protect(h)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"store": err.Error()})
		return
	}
	st := s.monitor.Current()
	code := http.StatusOK
	if st.State == core.StateDown {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]string{"store": "ok", "connector": st.State})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	tr, _ := s.store.RecentTransitions(r.Context(), 20)
	writeJSON(w, 200, map[string]any{"status": s.monitor.Current(), "transitions": tr})
}

func (s *Server) invocations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := core.InvocationFilter{Tool: q.Get("tool"), Status: q.Get("status"), SessionID: q.Get("session")}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	if since := q.Get("since"); since != "" {
		if t, err := time.Parse(time.RFC3339, since); err == nil {
			f.Since = t
		} else if d, err := time.ParseDuration(since); err == nil {
			f.Since = time.Now().Add(-d)
		}
	}
	list, err := s.store.ListInvocations(r.Context(), f)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) invocation(w http.ResponseWriter, r *http.Request) {
	inv, calls, err := s.store.GetInvocation(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if inv == nil {
		writeJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	if calls == nil {
		calls = []core.UpstreamCall{}
	}
	writeJSON(w, 200, map[string]any{"invocation": inv, "upstream_calls": calls})
}

func (s *Server) operations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := core.OperationFilter{Kind: q.Get("kind"), State: q.Get("state")}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	list, err := s.store.ListOperations(r.Context(), f)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) toolList(w http.ResponseWriter, r *http.Request) {
	if s.console == nil {
		writeJSON(w, 200, s.tools())
		return
	}
	defs, err := s.console.Tools(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(defs)
}

func (s *Server) toolCall(w http.ResponseWriter, r *http.Request) {
	if s.console == nil {
		writeJSON(w, 404, map[string]string{"error": "console disabled"})
		return
	}
	var args map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&args); err != nil && err.Error() != "EOF" {
		writeJSON(w, 400, map[string]string{"error": "body must be a JSON object of tool arguments"})
		return
	}
	body, isErr, err := s.console.Call(r.Context(), r.PathValue("name"), args)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"is_error": isErr, "result": body})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
