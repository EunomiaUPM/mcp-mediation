package dsagent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// Probe checks liveness, credentials, DSP versions and circuits of the ds-agent.
func (c *Client) Probe(ctx context.Context) core.ProbeResult {
	r := core.ProbeResult{At: time.Now()}
	start := time.Now()
	resp, err := c.do(ctx, request{method: http.MethodGet, route: "/health", url: c.path("/health"), noAuth: true})
	r.Latency = time.Since(start)
	if err != nil {
		r.Err = core.AsError(err).Message
		return r
	}
	if resp.status != http.StatusOK {
		r.Err = "health returned " + http.StatusText(resp.status)
		return r
	}
	r.HealthOK = true

	var vers struct {
		ProtocolVersions []struct {
			Version string `json:"version"`
			Path    string `json:"path"`
		} `json:"protocolVersions"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "/.well-known/dspace-version",
		url: c.path("/.well-known/dspace-version"), noAuth: true}, &vers); err == nil {
		for _, v := range vers.ProtocolVersions {
			r.DSPVersions = append(r.DSPVersions, v.Version+" "+v.Path)
		}
	}
	var circ struct {
		Circuits []core.Circuit `json:"circuits"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "/health/circuits",
		url: c.path("/health/circuits"), noAuth: true}, &circ); err == nil {
		r.Circuits = circ.Circuits
	}
	r.Circuits = append(r.Circuits, c.BreakerStates()...)

	// An authenticated read proves the credentials.
	ok := true
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "/api/v1/mates/all",
		url: c.path("/api/v1/mates/all") + "?limit=1"}, nil); err != nil {
		if core.IsCode(err, core.CodeConnectorUnauthorized) {
			ok = false
			r.AuthErr = core.AsError(err).Message
		}
	}
	r.AuthOK = &ok

	var did struct {
		ID string `json:"id"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "/.well-known/did.json",
		url: c.path("/.well-known/did.json"), noAuth: true}, &did); err == nil && did.ID != "" {
		r.Participant = &core.Participant{ID: did.ID, Me: true}
		var me json.RawMessage
		if _, err := c.call(ctx, request{method: http.MethodGet, route: "/api/v1/mates/myself",
			url: c.path("/api/v1/mates/myself")}, &me); err == nil {
			var m struct {
				Nick string `json:"participant_nick"`
			}
			_ = json.Unmarshal(me, &m)
			r.Participant.Nick = m.Nick
		}
	}
	return r
}
