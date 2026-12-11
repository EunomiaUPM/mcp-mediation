// Package dsagent is the HTTP adapter to the Eunomia ds-agent (consumer side) implementing core.Connector.
package dsagent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sony/gobreaker/v2"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// TokenSource gives the credential the ds-agent expects; an empty value means no auth header.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

type Options struct {
	BaseURL               string
	AuthHeader            string
	AuthScheme            string
	Tokens                TokenSource
	ConnectTimeout        time.Duration
	RequestTimeout        time.Duration
	DataplaneTimeout      time.Duration
	MaxAttempts           int
	InitialBackoff        time.Duration
	BreakerFailures       uint32
	BreakerWindow         time.Duration
	BreakerOpenFor        time.Duration
	CAFile                string
	InsecureSkipVerify    bool
	DataplaneAllowedHosts []string
	MaxDataBytes          int64
	Logger                *slog.Logger
	// OnCall observes every upstream call (metrics).
	OnCall func(core.UpstreamCall)
}

// Client implements core.Connector against one consumer ds-agent.
type Client struct {
	opt     Options
	base    *url.URL
	http    *http.Client
	data    *http.Client
	log     *slog.Logger
	mu      sync.Mutex
	breaker map[string]*gobreaker.CircuitBreaker[*http.Response]
	bff     bool
}

var _ core.Connector = (*Client)(nil)

func New(opt Options) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(opt.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("connector.base_url: %w", err)
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 1
	}
	if opt.MaxDataBytes <= 0 {
		opt.MaxDataBytes = 4 << 20
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: opt.ConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   opt.ConnectTimeout,
		ResponseHeaderTimeout: opt.DataplaneTimeout,
	}
	if opt.CAFile != "" || opt.InsecureSkipVerify {
		tc := &tls.Config{InsecureSkipVerify: opt.InsecureSkipVerify} //nolint:gosec // opt-in for dev stacks
		if opt.CAFile != "" {
			pem, err := os.ReadFile(opt.CAFile)
			if err != nil {
				return nil, fmt.Errorf("connector.tls.ca_file: %w", err)
			}
			pool, _ := x509.SystemCertPool()
			if pool == nil {
				pool = x509.NewCertPool()
			}
			pool.AppendCertsFromPEM(pem)
			tc.RootCAs = pool
		}
		tr.TLSClientConfig = tc
	}
	rt := otelhttp.NewTransport(tr, otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
		return "dsagent " + r.Method + " " + routeOf(r.Context())
	}))
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		opt:     opt,
		base:    u,
		http:    &http.Client{Transport: rt, Timeout: opt.RequestTimeout, CheckRedirect: noRedirect},
		data:    &http.Client{Transport: rt, Timeout: opt.DataplaneTimeout, CheckRedirect: noRedirect},
		log:     opt.Logger,
		breaker: map[string]*gobreaker.CircuitBreaker[*http.Response]{},
	}, nil
}

type routeKey struct{}

func withRoute(ctx context.Context, route string) context.Context {
	return context.WithValue(ctx, routeKey{}, route)
}

func routeOf(ctx context.Context) string {
	s, _ := ctx.Value(routeKey{}).(string)
	return s
}

func (c *Client) cb(host string) *gobreaker.CircuitBreaker[*http.Response] {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b, ok := c.breaker[host]; ok {
		return b
	}
	failures := c.opt.BreakerFailures
	if failures == 0 {
		failures = 5
	}
	b := gobreaker.NewCircuitBreaker[*http.Response](gobreaker.Settings{
		Name:     host,
		Interval: c.opt.BreakerWindow,
		Timeout:  c.opt.BreakerOpenFor,
		ReadyToTrip: func(cn gobreaker.Counts) bool {
			return cn.ConsecutiveFailures >= failures
		},
		OnStateChange: func(name string, from, to gobreaker.State) {
			c.log.Warn("ds-agent circuit changed", "host", name, "from", from.String(), "to", to.String())
		},
	})
	c.breaker[host] = b
	return b
}

// BreakerStates exposes the client-side circuits (for connector_status).
func (c *Client) BreakerStates() []core.Circuit {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Circuit
	for h, b := range c.breaker {
		out = append(out, core.Circuit{Host: "mcp->" + h, State: strings.ReplaceAll(b.State().String(), "-", "_")})
	}
	return out
}

type request struct {
	method   string
	route    string // template recorded for audit/metrics, e.g. /api/v1/negotiation-agent/negotiation-processes/{id}
	url      string // absolute URL
	body     any
	header   http.Header
	noAuth   bool
	data     bool // dataplane call: no ds-agent auth, longer timeout
	maxBytes int64
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// path builds an absolute URL under the base, escaping each path parameter.
func (c *Client) path(format string, params ...string) string {
	esc := make([]any, len(params))
	for i, p := range params {
		esc[i] = url.PathEscape(p)
	}
	return c.base.String() + fmt.Sprintf(format, esc...)
}

func (c *Client) do(ctx context.Context, r request) (*response, error) {
	attempts := 1
	if r.method == http.MethodGet && !r.data {
		attempts = c.opt.MaxAttempts
	}
	backoff := c.opt.InitialBackoff
	var lastErr error
	reauthed := false
	for attempt := 1; attempt <= attempts; attempt++ {
		resp, err := c.once(ctx, r, attempt)
		if err == nil && resp.status == http.StatusUnauthorized && !r.noAuth && !r.data && !reauthed && c.opt.Tokens != nil {
			// A 401 may mean an expired token: refresh once and retry.
			c.opt.Tokens.Invalidate()
			reauthed = true
			attempt--
			continue
		}
		if err == nil && !(resp.status == 502 || resp.status == 503 || resp.status == 504) {
			return resp, nil
		}
		if err == nil {
			lastErr = &statusError{resp: resp}
		} else {
			lastErr = err
			if core.IsCode(err, core.CodeConnectorUnavailable) && errors.Is(err, gobreaker.ErrOpenState) {
				break
			}
		}
		if attempt < attempts {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}
	}
	var se *statusError
	if errors.As(lastErr, &se) {
		return se.resp, nil
	}
	return nil, lastErr
}

type statusError struct{ resp *response }

func (e *statusError) Error() string { return fmt.Sprintf("status %d", e.resp.status) }

func (c *Client) once(ctx context.Context, r request, attempt int) (*response, error) {
	start := time.Now()
	call := core.UpstreamCall{InvocationID: core.InvocationID(ctx), Method: r.method, Route: r.route, Attempt: attempt, At: start}
	defer func() {
		call.Duration = time.Since(start)
		call.DurationMS = call.Duration.Milliseconds()
		core.RecorderFrom(ctx).Add(call)
		if c.opt.OnCall != nil {
			c.opt.OnCall(call)
		}
	}()

	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(withRoute(ctx, r.route), r.method, r.url, body)
	if err != nil {
		call.Error = err.Error()
		return nil, core.Errf(core.CodeInvalidArgument, "bad upstream request: %v", err)
	}
	req.Header.Set("Accept", "application/json, application/ld+json;q=0.9, */*;q=0.5")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range r.header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if !r.noAuth && !r.data && c.opt.Tokens != nil {
		tok, err := c.opt.Tokens.Token(ctx)
		if err != nil {
			call.Error = "token: " + err.Error()
			return nil, &core.Error{Code: core.CodeConnectorUnauthorized, Message: "cannot obtain a token for the ds-agent", Cause: err}
		}
		if tok != "" {
			v := tok
			if c.opt.AuthScheme != "" {
				v = c.opt.AuthScheme + " " + tok
			}
			req.Header.Set(c.opt.AuthHeader, v)
		}
	}
	client := c.http
	if r.data {
		client = c.data
	}
	httpResp, err := c.cb(req.URL.Host).Execute(func() (*http.Response, error) {
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 500 {
			// Count 5xx as breaker failures but still hand the response back.
			return resp, &breakerStatus{resp: resp}
		}
		return resp, nil
	})
	var bs *breakerStatus
	if errors.As(err, &bs) {
		httpResp, err = bs.resp, nil
	}
	if err != nil {
		call.Error = err.Error()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &core.Error{Code: core.CodeConnectorUnavailable, Message: "the ds-agent is unreachable", Retryable: true, Cause: err}
	}
	defer httpResp.Body.Close()
	limit := r.maxBytes
	if limit <= 0 {
		limit = 16 << 20
	}
	b, err := io.ReadAll(io.LimitReader(httpResp.Body, limit+1))
	call.StatusCode = httpResp.StatusCode
	if err != nil {
		call.Error = err.Error()
		return nil, &core.Error{Code: core.CodeConnectorUnavailable, Message: "reading the ds-agent response failed", Retryable: true, Cause: err}
	}
	if int64(len(b)) > limit {
		b = b[:limit]
	}
	if httpResp.StatusCode >= 400 {
		call.Error = http.StatusText(httpResp.StatusCode)
	}
	return &response{status: httpResp.StatusCode, header: httpResp.Header, body: b}, nil
}

type breakerStatus struct{ resp *http.Response }

func (e *breakerStatus) Error() string { return fmt.Sprintf("upstream status %d", e.resp.StatusCode) }

// call performs a JSON request and decodes a 2xx body into out (if non-nil).
func (c *Client) call(ctx context.Context, r request, out any) (*response, error) {
	resp, err := c.do(ctx, r)
	if err != nil {
		return nil, err
	}
	if resp.status >= 300 {
		return resp, mapError(resp, r)
	}
	if out != nil && len(bytes.TrimSpace(resp.body)) > 0 {
		if err := json.Unmarshal(resp.body, out); err != nil {
			return resp, &core.Error{Code: core.CodeUpstream, Message: "unexpected response shape from " + r.route, Cause: err}
		}
	}
	return resp, nil
}

// apiError covers both the ymir error body and the DSP error body.
type apiError struct {
	Message   string   `json:"message"`
	ErrorCode any      `json:"error_code"`
	Details   any      `json:"details"`
	Reasons   []string `json:"reasons"`
	Code      string   `json:"code"`
	Reason    any      `json:"reason"`
}

func mapError(resp *response, r request) error {
	var ae apiError
	_ = json.Unmarshal(resp.body, &ae)
	msg := strings.TrimSpace(strings.Join(nonEmpty(ae.Message, toText(ae.Details), strings.Join(ae.Reasons, "; "),
		ae.Code, toText(ae.Reason)), ": "))
	if msg == "" {
		msg = strings.TrimSpace(string(resp.body))
	}
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	if msg == "" {
		msg = http.StatusText(resp.status)
	}
	e := &core.Error{Status: resp.status, Message: fmt.Sprintf("%s %s -> %d: %s", r.method, r.route, resp.status, msg)}
	lower := strings.ToLower(msg)
	switch {
	case resp.status == http.StatusUnauthorized || (resp.status == http.StatusForbidden && !strings.Contains(r.route, "/dsp/")):
		e.Code = core.CodeConnectorUnauthorized
	case strings.Contains(r.route, "/dsp/") && (strings.Contains(lower, "gnap") || strings.Contains(lower, "token") ||
		strings.Contains(lower, "not onboarded") || strings.Contains(lower, "peer") && strings.Contains(lower, "not found") ||
		strings.Contains(lower, "mate")):
		e.Code = core.CodeProviderNotOnboarded
		e.Hint = "the consumer has no GNAP token for this provider: run the onboarding (peer-connection/connect)"
	case resp.status == http.StatusNotFound:
		e.Code = core.CodeNotFound
	case strings.Contains(r.route, "/dsp/") && (strings.Contains(lower, "missing resource") || strings.Contains(lower, "no connector") ||
		strings.Contains(lower, "no access") || strings.Contains(lower, "not found") || strings.Contains(lower, "-> 404") ||
		strings.Contains(lower, "403 forbidden")):
		// The provider refused or lacks the resource; retrying the same call will not help.
		e.Code = core.CodeNotFound
		e.Hint = "the provider has no servable resource for this request; check the id with list_datasets"
	case resp.status == http.StatusTooManyRequests:
		e.Code, e.Retryable = core.CodeRateLimited, true
	case resp.status == http.StatusBadRequest || resp.status == http.StatusUnprocessableEntity:
		e.Code = core.CodeInvalidArgument
	case resp.status >= 500:
		e.Code, e.Retryable = core.CodeUpstream, resp.status >= 502
	default:
		e.Code = core.CodeUpstream
	}
	return e
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" && s != "null" {
			out = append(out, s)
		}
	}
	return out
}

func toText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		var parts []string
		for _, p := range x {
			parts = append(parts, toText(p))
		}
		return strings.Join(parts, "; ")
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}
