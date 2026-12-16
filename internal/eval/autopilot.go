package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type httpRoundTripper = http.RoundTripper

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.rt.RoundTrip(r)
}

func authClient(token string) *http.Client {
	if token == "" {
		return http.DefaultClient
	}
	return &http.Client{Transport: bearer{rt: http.DefaultTransport, token: token}}
}

// Autopilot plays the provider's operator in tests: it agrees REQUESTED/ACCEPTED negotiations and
// finalizes VERIFIED ones, only those this MCP opened on the consumer (eunomia:agent = initiator).
type Autopilot struct {
	provider  string
	consumer  string
	initiator string
	log       io.Writer
	http      *http.Client
	done      map[string]string
}

type autopilotProcess struct {
	ID          string         `json:"id"`
	Role        string         `json:"role"`
	State       string         `json:"state"`
	Properties  map[string]any `json:"properties"`
	Correlation struct {
		ConsumerPID string `json:"consumerPid"`
	} `json:"correlation"`
}

func NewAutopilot(provider, consumer, initiator string, log io.Writer) *Autopilot {
	if initiator == "" {
		initiator = "mcp"
	}
	return &Autopilot{provider: strings.TrimRight(provider, "/"), consumer: strings.TrimRight(consumer, "/"),
		initiator: initiator, log: log, http: &http.Client{Timeout: 10 * time.Second}, done: map[string]string{}}
}

func (a *Autopilot) Run(ctx context.Context) {
	for {
		a.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(700 * time.Millisecond):
		}
	}
}

// processes lists up to 100 negotiation processes of a ds-agent.
func (a *Autopilot) processes(ctx context.Context, base string) ([]autopilotProcess, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/negotiation-agent/negotiation-processes?limit=100", nil)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: status %d", base, resp.StatusCode)
	}
	var page struct {
		Items []autopilotProcess `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return nil, err
	}
	return page.Items, nil
}

// ours returns the consumerPids of the consumer processes this MCP tagged as its own.
func (a *Autopilot) ours(ctx context.Context) (map[string]bool, error) {
	items, err := a.processes(ctx, a.consumer)
	if err != nil {
		return nil, err
	}
	pids := map[string]bool{}
	for _, p := range items {
		if tag, _ := p.Properties["eunomia:agent"].(string); tag == a.initiator && p.Correlation.ConsumerPID != "" {
			pids[p.Correlation.ConsumerPID] = true
		}
	}
	return pids, nil
}

// Tick runs one pass over the provider's processes; one the MCP did not open is never touched.
func (a *Autopilot) Tick(ctx context.Context) {
	ours, err := a.ours(ctx)
	if err != nil {
		return
	}
	items, err := a.processes(ctx, a.provider)
	if err != nil {
		return
	}
	for _, p := range items {
		if !strings.EqualFold(p.Role, "provider") || !ours[p.Correlation.ConsumerPID] {
			continue
		}
		state := strings.ToUpper(p.State)
		if a.done[p.ID] == state {
			continue
		}
		var route, typ string
		switch state {
		case "REQUESTED", "ACCEPTED":
			route, typ = "setup-agreement", "RpcNegotiationAgreementMessage"
		case "VERIFIED":
			route, typ = "setup-finalization", "RpcNegotiationFinalizationMessage"
		default:
			continue
		}
		body, _ := json.Marshal(map[string]any{"@context": "https://w3id.org/eunomia/v1/context.jsonld", "@type": typ, "@id": p.ID})
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.provider+"/dsp/current/negotiations/rpc/"+route, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		res, err := a.http.Do(r)
		if err != nil {
			continue
		}
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		res.Body.Close()
		a.done[p.ID] = state
		fmt.Fprintf(a.log, "[autopilot] provider %s on %s (%s) -> %d %s\n", route, p.ID, state, res.StatusCode,
			strings.TrimSpace(string(msg)))
	}
}
