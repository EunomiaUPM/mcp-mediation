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
// finalizes VERIFIED ones. In production the provider decides at its own pace.
type Autopilot struct {
	base string
	log  io.Writer
	http *http.Client
	done map[string]string
}

func NewAutopilot(base string, log io.Writer) *Autopilot {
	return &Autopilot{base: strings.TrimRight(base, "/"), log: log, http: &http.Client{Timeout: 10 * time.Second},
		done: map[string]string{}}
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

// Tick runs one pass over the provider's negotiation processes.
func (a *Autopilot) Tick(ctx context.Context) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/api/v1/negotiation-agent/negotiation-processes?limit=100", nil)
	resp, err := a.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var page struct {
		Items []struct {
			ID    string `json:"id"`
			Role  string `json:"role"`
			State string `json:"state"`
		} `json:"items"`
	}
	if json.NewDecoder(resp.Body).Decode(&page) != nil {
		return
	}
	for _, p := range page.Items {
		if !strings.EqualFold(p.Role, "provider") {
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
		r, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/dsp/current/negotiations/rpc/"+route, bytes.NewReader(body))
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
