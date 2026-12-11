// Package telemetry sets up slog, OpenTelemetry traces and the mcpds_* metrics.
package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

type Telemetry struct {
	Log      *slog.Logger
	Tracer   trace.Tracer
	Metrics  *Metrics
	registry *prometheus.Registry
	shutdown []func(context.Context) error
	closers  []io.Closer
}

// NewLogger never writes to stdout: with the stdio transport stdout carries the MCP protocol.
func NewLogger(cfg config.Log, version string) (*slog.Logger, io.Closer, error) {
	var w io.Writer = os.Stderr
	var closer io.Closer
	if cfg.Output != "" && cfg.Output != "stderr" {
		if cfg.Output == "stdout" || cfg.Output == "/dev/stdout" {
			return nil, nil, errors.New("telemetry.log.output cannot be stdout")
		}
		f, err := os.OpenFile(cfg.Output, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, nil, err
		}
		w, closer = f, f
	}
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(cfg.Level))
	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if cfg.Format == "text" {
		h = slog.NewTextHandler(w, opts)
	} else {
		h = slog.NewJSONHandler(w, opts)
	}
	return slog.New(traceHandler{h}).With("service", "mcp-dsagent", "version", version), closer, nil
}

// traceHandler adds trace_id/span_id from the context to every record.
type traceHandler struct{ slog.Handler }

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	if id := core.InvocationID(ctx); id != "" {
		r.AddAttrs(slog.String("invocation_id", id))
	}
	return h.Handler.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return traceHandler{h.Handler.WithAttrs(a)}
}
func (h traceHandler) WithGroup(n string) slog.Handler { return traceHandler{h.Handler.WithGroup(n)} }

func Setup(ctx context.Context, cfg config.Telemetry, serviceName, version string) (*Telemetry, error) {
	log, closer, err := NewLogger(cfg.Log, version)
	if err != nil {
		return nil, err
	}
	t := &Telemetry{Log: log}
	if closer != nil {
		t.closers = append(t.closers, closer)
	}
	res, _ := resource.Merge(resource.Default(), resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceName(serviceName), semconv.ServiceVersion(version)))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Debug("otel", "error", err) }))

	if cfg.Traces.Enabled || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" {
		exp, err := otlptracegrpc.New(ctx, endpointOpt()...)
		if err != nil {
			return nil, err
		}
		tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res),
			sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.Traces.SampleRatio))))
		otel.SetTracerProvider(tp)
		t.shutdown = append(t.shutdown, tp.Shutdown)
		log.Info("tracing enabled (OTLP gRPC)")
	}
	t.Tracer = otel.Tracer("mcp-dsagent")

	var readers []sdkmetric.Option
	if cfg.Metrics.Prometheus {
		t.registry = prometheus.NewRegistry()
		exp, err := otelprom.New(otelprom.WithRegisterer(t.registry), otelprom.WithoutScopeInfo())
		if err != nil {
			return nil, err
		}
		readers = append(readers, sdkmetric.WithReader(exp))
	}
	if cfg.Metrics.OTLP {
		exp, err := otlpmetricgrpc.New(ctx)
		if err != nil {
			return nil, err
		}
		readers = append(readers, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(15*time.Second))))
	}
	mp := sdkmetric.NewMeterProvider(append(readers, sdkmetric.WithResource(res))...)
	otel.SetMeterProvider(mp)
	t.shutdown = append(t.shutdown, mp.Shutdown)
	t.Metrics, err = newMetrics(mp.Meter("mcp-dsagent"))
	if err != nil {
		return nil, err
	}
	return t, nil
}

// endpointOpt allows a plain host:port in OTEL_EXPORTER_OTLP_ENDPOINT for local collectors.
func endpointOpt() []otlptracegrpc.Option {
	ep := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if ep == "" || strings.HasPrefix(ep, "https://") {
		return nil
	}
	return []otlptracegrpc.Option{otlptracegrpc.WithInsecure()}
}

// PrometheusHandler serves /metrics, or nil when Prometheus export is off.
func (t *Telemetry) PrometheusHandler() http.Handler {
	if t.registry == nil {
		return nil
	}
	return promhttp.HandlerFor(t.registry, promhttp.HandlerOpts{})
}

func (t *Telemetry) Shutdown(ctx context.Context) {
	for _, f := range t.shutdown {
		_ = f(ctx)
	}
	for _, c := range t.closers {
		_ = c.Close()
	}
}

// Metrics are the mcpds_* instruments (docs/04-diseno.md §8.3).
type Metrics struct {
	ToolInvocations  metric.Int64Counter
	ToolDuration     metric.Float64Histogram
	ToolResultBytes  metric.Int64Histogram
	ToolTruncated    metric.Int64Counter
	RateLimited      metric.Int64Counter
	UpstreamRequests metric.Int64Counter
	UpstreamDuration metric.Float64Histogram
	ConnectorState   metric.Int64Gauge
	ProbeLatency     metric.Float64Histogram
	Transitions      metric.Int64Counter
	TokenExpiry      metric.Int64Gauge
	NegotiationWait  metric.Float64Histogram
	StoreWriteErrors metric.Int64Counter
	SessionsActive   metric.Int64UpDownCounter
}

func newMetrics(m metric.Meter) (*Metrics, error) {
	var errs []error
	c := func(name, desc string) metric.Int64Counter {
		x, err := m.Int64Counter(name, metric.WithDescription(desc))
		errs = append(errs, err)
		return x
	}
	h := func(name, desc, unit string) metric.Float64Histogram {
		x, err := m.Float64Histogram(name, metric.WithDescription(desc), metric.WithUnit(unit),
			metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120))
		errs = append(errs, err)
		return x
	}
	g := func(name, desc string) metric.Int64Gauge {
		x, err := m.Int64Gauge(name, metric.WithDescription(desc))
		errs = append(errs, err)
		return x
	}
	bytesH, err := m.Int64Histogram("mcpds_tool_result_bytes", metric.WithDescription("Result size"), metric.WithUnit("By"))
	errs = append(errs, err)
	sessions, err := m.Int64UpDownCounter("mcpds_mcp_sessions_active", metric.WithDescription("Open MCP sessions"))
	errs = append(errs, err)
	out := &Metrics{
		ToolInvocations:  c("mcpds_tool_invocations_total", "Tool invocations"),
		ToolDuration:     h("mcpds_tool_duration_seconds", "Tool duration", "s"),
		ToolResultBytes:  bytesH,
		ToolTruncated:    c("mcpds_tool_truncated_total", "Truncated results"),
		RateLimited:      c("mcpds_rate_limited_total", "Rejected by rate limit"),
		UpstreamRequests: c("mcpds_upstream_requests_total", "Calls to the ds-agent"),
		UpstreamDuration: h("mcpds_upstream_duration_seconds", "ds-agent call duration", "s"),
		ConnectorState:   g("mcpds_connector_state", "1 for the current connector state"),
		ProbeLatency:     h("mcpds_connector_probe_latency_seconds", "Probe latency", "s"),
		Transitions:      c("mcpds_connector_transitions_total", "Connector state transitions"),
		TokenExpiry:      g("mcpds_token_expiry_seconds", "Seconds until the connector token expires"),
		NegotiationWait:  h("mcpds_negotiation_wait_seconds", "Time waiting for negotiations", "s"),
		StoreWriteErrors: c("mcpds_store_write_errors_total", "Failed audit writes"),
		SessionsActive:   sessions,
	}
	return out, errors.Join(errs...)
}

var connectorStates = []string{core.StateUnknown, core.StateUp, core.StateDegraded, core.StateUnauthorized, core.StateDown}

// SetConnectorState records a one-hot gauge of the connector state.
func (m *Metrics) SetConnectorState(ctx context.Context, state string) {
	for _, s := range connectorStates {
		v := int64(0)
		if s == state {
			v = 1
		}
		m.ConnectorState.Record(ctx, v, metric.WithAttributes(attribute.String("state", s)))
	}
}

// Upstream records one ds-agent call.
func (m *Metrics) Upstream(c core.UpstreamCall) {
	class := "error"
	if c.StatusCode > 0 {
		class = string(rune('0'+c.StatusCode/100)) + "xx"
	}
	ctx := context.Background()
	m.UpstreamRequests.Add(ctx, 1, metric.WithAttributes(attribute.String("route", c.Route),
		attribute.String("method", c.Method), attribute.String("status_class", class)))
	m.UpstreamDuration.Record(ctx, c.Duration.Seconds(), metric.WithAttributes(attribute.String("route", c.Route),
		attribute.String("method", c.Method)))
}
