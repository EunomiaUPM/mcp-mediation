// Package app wires configuration, adapters and use cases into a running service.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eunomia-upm/mcp-dsagent/internal/admin"
	"github.com/eunomia-upm/mcp-dsagent/internal/auth"
	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/core"
	"github.com/eunomia-upm/mcp-dsagent/internal/dsagent"
	"github.com/eunomia-upm/mcp-dsagent/internal/mcpserver"
	"github.com/eunomia-upm/mcp-dsagent/internal/store"
	"github.com/eunomia-upm/mcp-dsagent/internal/telemetry"
	"github.com/eunomia-upm/mcp-dsagent/internal/webui"
)

type App struct {
	Config  *config.Config
	Tel     *telemetry.Telemetry
	Store   *store.SQL
	Writer  *store.Writer
	Client  *dsagent.Client
	Monitor *core.StatusMonitor
	MCP     *mcpserver.Server
	Admin   *admin.Server
	Log     *slog.Logger
}

// Build creates every component; nothing is served yet.
func Build(ctx context.Context, cfg *config.Config, version string) (*App, error) {
	tel, err := telemetry.Setup(ctx, cfg.Telemetry, cfg.Server.Name, version)
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	log := tel.Log
	st, err := store.Open(ctx, cfg.Store.Driver, cfg.Store.DSN)
	if err != nil {
		return nil, err
	}
	writer := store.NewWriter(st, log, func() { tel.Metrics.StoreWriteErrors.Add(context.Background(), 1) })

	tokens, err := auth.New(cfg.Connector.Auth, &http.Client{Timeout: cfg.Connector.Timeouts.Request})
	if err != nil {
		return nil, err
	}
	cc := cfg.Connector
	client, err := dsagent.New(dsagent.Options{
		BaseURL: cc.BaseURL, AuthHeader: cc.Auth.Header, AuthScheme: cc.Auth.Scheme, Tokens: tokens,
		ConnectTimeout: cc.Timeouts.Connect, RequestTimeout: cc.Timeouts.Request, DataplaneTimeout: cc.Timeouts.Dataplane,
		MaxAttempts: cc.Retries.MaxAttempts, InitialBackoff: cc.Retries.InitialBackoff,
		BreakerFailures: cc.Breaker.Failures, BreakerWindow: cc.Breaker.Window, BreakerOpenFor: cc.Breaker.OpenFor,
		CAFile: cc.TLS.CAFile, InsecureSkipVerify: cc.TLS.InsecureSkipVerify,
		DataplaneAllowedHosts: cc.DataplaneAllowedHosts, MaxDataBytes: int64(cfg.Tools.MaxResultBytes) * 16,
		Logger: log.With("component", "dsagent"), OnCall: tel.Metrics.Upstream,
	})
	if err != nil {
		return nil, err
	}
	client.UseBFF(cfg.Transfer.UseBFFRPC)

	clock := core.SystemClock{}
	monitor := core.NewStatusMonitor(client, st, clock, log.With("component", "status"), core.StatusConfig{
		BaseURL: cc.BaseURL, AuthMode: cc.Auth.Mode, Interval: cc.Probe.Interval, IntervalWhenDown: cc.Probe.IntervalWhenDown,
		FailuresToDown: cc.Probe.FailuresToDown, DegradedLatency: cc.Probe.DegradedLatency, ProbeSample: cfg.Store.ProbeSample,
	})
	monitor.TokenExpiry(tokens.Expiry)
	monitor.OnProbe(func(p core.ProbeResult) {
		tel.Metrics.ProbeLatency.Record(context.Background(), p.Latency.Seconds())
		if e := tokens.Expiry(); e != nil {
			tel.Metrics.TokenExpiry.Record(context.Background(), int64(time.Until(*e).Seconds()))
		}
	})
	monitor.OnTransition(func(t core.StateTransition, s core.ConnectorStatus) {
		tel.Metrics.SetConnectorState(context.Background(), s.State)
		tel.Metrics.Transitions.Add(context.Background(), 1, metric.WithAttributes(
			attribute.String("from", t.From), attribute.String("to", t.To)))
	})
	tel.Metrics.SetConnectorState(ctx, core.StateUnknown)

	peers := make([]core.Peer, 0, len(cc.Peers))
	for _, p := range cc.Peers {
		peers = append(peers, core.Peer{Alias: p.Alias, DID: p.DID, URL: p.URL, DSPAddress: p.DSPAddress, Description: p.Description})
	}
	pr := core.NewPeers(client, log.With("component", "peers"), peers)
	poll := core.Backoff{Initial: cfg.Negotiation.PollInitial, Max: cfg.Negotiation.PollMax}
	local := map[string]core.Visualization{}
	for _, r := range cfg.Tools.Visualizations {
		local[r.DatasetID] = core.Visualization{Chart: r.Chart, X: r.X, Y: r.Y, Title: r.Title, Unit: r.Unit,
			Columns: r.Columns, Labels: r.Labels, Rows: r.Rows}
	}
	viz := core.NewVisualizations(local, clock.Now)
	disc := core.NewDiscovery(client, pr, st, clock, core.DiscoveryConfig{CacheTTL: cfg.Catalog.CacheTTL,
		MaxLimit: cfg.Catalog.MaxLimit, IncludeRawOffers: cfg.Catalog.IncludeRawOffers, Viz: viz})
	contr := core.NewContracting(client, pr, st, clock, log.With("component", "contracting"), core.ContractingConfig{
		AutoVerify: cfg.Negotiation.AutoVerify, AcceptOffers: true, MaxWait: cfg.Negotiation.MaxWait, Poll: poll,
		Initiator: cfg.Negotiation.Initiator})
	acc := core.NewAccess(client, pr, st, clock, log.With("component", "access"), contr, core.AccessConfig{
		Format: cfg.Transfer.Format, MaxWait: cfg.Transfer.MaxWait, Poll: poll, AutoContract: cfg.Orchestration.AutoContract,
		OrchMaxWait: cfg.Orchestration.MaxWait, Initiator: cfg.Negotiation.Initiator, MaxDataBytes: cfg.Tools.MaxResultBytes * 4,
		Viz: viz})

	srv := mcpserver.New(mcpserver.Deps{Config: cfg, Telemetry: tel, Monitor: monitor, Peers: pr, Discovery: disc,
		Contracting: contr, Access: acc, Store: st, Writer: writer, Version: version})
	adm := admin.New(cfg.Admin, st, monitor, tel.PrometheusHandler(), srv.ToolNames)
	adm.SetConsole(srv.Console(), map[string]any{"version": version, "schema_version": cfg.Tools.SchemaVersion,
		"transport": cfg.Server.Transport, "connector": cfg.Connector.BaseURL, "gui": webui.Enabled(), "config": cfg.Masked()})
	if webui.Enabled() {
		// The console is static; its API calls go to the protected /admin routes of the same listener.
		adm.Mount("GET /ui/", webui.Handler("/ui/"))
		adm.Mount("GET /{$}", http.RedirectHandler("/ui/", http.StatusFound))
	}

	return &App{Config: cfg, Tel: tel, Store: st, Writer: writer, Client: client, Monitor: monitor, MCP: srv,
		Admin: adm, Log: log}, nil
}

// Run probes the connector, serves MCP and admin until ctx ends, then shuts down in order.
func (a *App) Run(ctx context.Context) error {
	cfg := a.Config
	first := a.Monitor.ProbeNow(ctx, "startup")
	a.Log.Info("connector probed", "state", first.State, "base_url", cfg.Connector.BaseURL)
	if cfg.Startup.RequireConnector && first.State != core.StateUp && first.State != core.StateDegraded {
		return fmt.Errorf("connector is %s and startup.require_connector is set", first.State)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Monitor.Run(ctx) }()
	go func() { defer wg.Done(); a.purgeLoop(ctx) }()

	var servers []*http.Server
	errCh := make(chan error, 3)
	if addr := cfg.AdminAddr(); addr != "" {
		hs := &http.Server{Addr: addr, Handler: a.Admin.Handler(), ReadHeaderTimeout: 5 * time.Second}
		switch err := listen(hs, errCh); {
		case err == nil:
			servers = append(servers, hs)
			a.Log.Info("admin listening", "addr", addr, "console", webui.Enabled())
		case cfg.Server.Transport == "stdio":
			// MCP hosts may spawn several stdio instances; only the first one gets the admin port.
			a.Log.Warn("admin listener disabled for this instance", "addr", addr, "error", err)
		default:
			return fmt.Errorf("admin: %w", err)
		}
	}

	switch cfg.Server.Transport {
	case "http":
		mux, err := a.HTTPHandler()
		if err != nil {
			return err
		}
		hs := &http.Server{Addr: cfg.Server.HTTP.Addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		if err := listen(hs, errCh); err != nil {
			return fmt.Errorf("mcp http: %w", err)
		}
		servers = append(servers, hs)
		a.Log.Info("mcp listening (streamable http)", "addr", cfg.Server.HTTP.Addr, "path", cfg.Server.HTTP.Path,
			"console", cfg.AdminShared() && webui.Enabled())
		select {
		case <-ctx.Done():
		case err := <-errCh:
			a.Log.Error("server stopped", "error", err)
		}
	default:
		a.Log.Info("mcp serving on stdio")
		if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			a.Log.Warn("stdin is a terminal: the stdio transport waits for an MCP client (Claude, MCP Inspector) to " +
				"speak JSON-RPC. To try the tools by hand use `mcp-dsagent tool list` / `tool call`, or serve over " +
				"HTTP with `--transport http`.")
		}
		go func() { errCh <- a.MCP.RunStdio(ctx) }()
		select {
		case <-ctx.Done():
		case err := <-errCh:
			if err != nil {
				a.Log.Warn("stdio session ended", "error", err)
			}
		}
	}

	cancel()
	sctx, scancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer scancel()
	for _, hs := range servers {
		_ = hs.Shutdown(sctx)
	}
	wg.Wait()
	a.Close(sctx)
	return nil
}

// HTTPHandler serves MCP at server.http.path and, unless admin.addr gives them their own listener, the console,
// admin API, probes and metrics on the same port.
func (a *App) HTTPHandler() (http.Handler, error) {
	h, err := a.MCP.HTTPHandler()
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	// Some clients (ChatGPT's connector scan, MCP Inspector) call the endpoint with a trailing slash.
	base := strings.TrimRight(a.Config.Server.HTTP.Path, "/")
	mux.Handle(base, h)
	mux.Handle(base+"/{$}", h)
	if a.Config.AdminShared() {
		mux.Handle("/", a.Admin.Handler())
	}
	return mux, nil
}

func listen(hs *http.Server, errCh chan<- error) error {
	ln, err := net.Listen("tcp", hs.Addr)
	if err != nil {
		return err
	}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	return nil
}

func (a *App) purgeLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		r := a.Config.Store.Retention
		n, err := a.Store.Purge(ctx, time.Now().AddDate(0, 0, -r.InvocationsDays), time.Now().AddDate(0, 0, -r.StateDays))
		if err != nil && ctx.Err() == nil {
			a.Log.Warn("purge failed", "error", err)
		} else if n > 0 {
			a.Log.Info("purged old audit rows", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Close flushes audit writes, closes the store and the telemetry exporters.
func (a *App) Close(ctx context.Context) {
	a.Writer.Close()
	_ = a.Store.Close()
	a.Tel.Shutdown(ctx)
}
