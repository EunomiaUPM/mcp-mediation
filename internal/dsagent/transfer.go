package dsagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

const (
	trAPI           = "/api/v1/transfer-agent"
	routeTrRequest  = "/dsp/current/transfers/rpc/setup-request"
	routeTrComplete = "/dsp/current/transfers/rpc/setup-completion"
	routeTrTerm     = "/dsp/current/transfers/rpc/setup-termination"
	routeTrBFF      = "/dsp/current/transfers/bff-rpc/setup-request"
)

// UseBFF switches transfer requests to the BFF RPC (transfer.use_bff_rpc).
func (c *Client) UseBFF(on bool) { c.bff = on }

func (p processView) transfer() core.Transfer {
	t := core.Transfer{ID: p.ID, State: strings.ToUpper(p.State), AgreementID: p.Correlation.AgreementID,
		PeerID: p.Correlation.PeerParticipantID, Error: errorText(p.ErrorDetails)}
	if t.Error == "" && len(p.StateMetadata.Reason) > 0 {
		t.Error = strings.Join(p.StateMetadata.Reason, "; ")
	}
	return t
}

func (c *Client) RequestTransfer(ctx context.Context, peer core.Peer, agreementID, format string) (core.Transfer, error) {
	route := routeTrRequest
	if c.bff {
		route = routeTrBFF
	}
	body := map[string]any{
		"@context":            eunomiaContext,
		"@type":               "RpcTransferRequestMessage",
		"associatedAgentPeer": peer.DID,
		"agreementId":         agreementID,
		"format":              format,
		"providerAddress":     peer.DSPAddress,
		"autoStart":           true,
	}
	var res struct {
		Model processView `json:"transferAgentModel"`
	}
	if _, err := c.call(ctx, request{method: http.MethodPost, route: route, url: c.path(route), body: body}, &res); err != nil {
		return core.Transfer{}, err
	}
	if res.Model.ID == "" {
		return core.Transfer{}, core.Errf(core.CodeUpstream, "the ds-agent did not return a transfer id")
	}
	t := res.Model.transfer()
	t.Format = format
	if t.AgreementID == "" {
		t.AgreementID = agreementID
	}
	return t, nil
}

func (c *Client) GetTransfer(ctx context.Context, id string) (core.Transfer, error) {
	resp, err := c.call(ctx, request{method: http.MethodGet, route: trAPI + "/transfer-processes/{id}",
		url: c.path(trAPI+"/transfer-processes/%s", id)}, nil)
	if err != nil {
		return core.Transfer{}, err
	}
	var p processView
	if err := json.Unmarshal(resp.body, &p); err != nil {
		return core.Transfer{}, core.Errf(core.CodeUpstream, "unexpected transfer process shape")
	}
	t := p.transfer()
	var props struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(resp.body, &props)
	if f, ok := props.Properties["format"].(string); ok {
		t.Format = f
	}
	return t, nil
}

func (c *Client) TagTransfer(ctx context.Context, transferID string, props map[string]any) error {
	_, err := c.call(ctx, request{method: http.MethodPut, route: trAPI + "/transfer-processes/{id}",
		url: c.path(trAPI+"/transfer-processes/%s", transferID), body: map[string]any{"properties": props}}, nil)
	return err
}

func (c *Client) CompleteTransfer(ctx context.Context, id string) error {
	return c.rpcByID(ctx, routeTrComplete, "RpcTransferCompletionMessage", id, nil)
}

func (c *Client) TerminateTransfer(ctx context.Context, id, reason string) error {
	return c.rpcByID(ctx, routeTrTerm, "RpcTransferTerminationMessage", id,
		map[string]any{"code": "mcp-stop", "reason": []string{reason}})
}

const dpAPI = trAPI + "/dataplane/dataplane-processes"

// DataplaneAccess reads the consumer dataplane of a transfer: proxy address and pull token.
func (c *Client) DataplaneAccess(ctx context.Context, transferID string) (core.DataplaneAccess, error) {
	var dp struct {
		ID              string `json:"id"`
		State           string `json:"state"`
		InteractionMode string `json:"interactionMode"`
		IngressConfig   struct {
			HTTPListener struct {
				Token string `json:"token"`
			} `json:"HttpListener"`
		} `json:"ingressConfig"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: dpAPI + "/transfer-process/{id}",
		url: c.path(dpAPI+"/transfer-process/%s", transferID)}, &dp); err != nil {
		if core.IsCode(err, core.CodeNotFound) {
			return core.DataplaneAccess{}, core.Errf(core.CodeTransferNotReady, "transfer %s has no dataplane yet", transferID)
		}
		return core.DataplaneAccess{}, err
	}
	acc := core.DataplaneAccess{DataplaneID: dp.ID, State: dp.State, InteractionMode: dp.InteractionMode,
		Token: core.NewSecret(dp.IngressConfig.HTTPListener.Token)}
	var info struct {
		IngressURL      string `json:"ingress_url"`
		InteractionMode string `json:"interaction_mode"`
	}
	if dp.ID != "" {
		if _, err := c.call(ctx, request{method: http.MethodGet, route: dpAPI + "/{id}/info",
			url: c.path(dpAPI+"/%s/info", dp.ID)}, &info); err == nil {
			acc.IngressURL = info.IngressURL
			acc.InteractionMode = firstNonEmpty(info.InteractionMode, acc.InteractionMode)
		}
		if acc.IngressURL == "" {
			acc.IngressURL = c.path("/dataplane/proxy/%s", dp.ID)
		}
	}
	return acc, nil
}

// dataplaneProxyPrefix is the path of the consumer's pull proxy.
const dataplaneProxyPrefix = "/dataplane/proxy/"

// FetchData reads through the consumer dataplane proxy; the bearer token is attached here and nowhere else.
func (c *Client) FetchData(ctx context.Context, acc core.DataplaneAccess, req core.DataRequest) (core.DataResponse, error) {
	target, err := c.ingress(acc.IngressURL, req)
	if err != nil {
		return core.DataResponse{}, err
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+acc.Token.Reveal())
	resp, err := c.do(ctx, request{method: http.MethodGet, route: "/dataplane/proxy/{id}/*", url: target, header: h,
		data: true, maxBytes: c.opt.MaxDataBytes})
	if err != nil {
		return core.DataResponse{}, err
	}
	switch {
	case resp.status == http.StatusUnauthorized:
		return core.DataResponse{}, core.Errf(core.CodeTransferNotReady, "the dataplane rejected the pull token").
			WithHint("the transfer may not be STARTED yet; check get_transfer")
	case resp.status == http.StatusForbidden || resp.status == http.StatusGone:
		return core.DataResponse{}, core.Errf(core.CodeTransferSuspended, "the dataplane refuses access (HTTP %d)", resp.status).
			WithHint("the transfer is suspended or terminated; check get_transfer")
	}
	return core.DataResponse{Status: resp.status, ContentType: resp.header.Get("Content-Type"), Body: resp.body}, nil
}

// ingress builds the proxy URL, refusing hosts other than the connector's or explicitly allowed ones (SSRF guard).
func (c *Client) ingress(base string, req core.DataRequest) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", core.Errf(core.CodeUpstream, "the dataplane returned an invalid ingress URL")
	}
	allowed := strings.EqualFold(u.Host, c.base.Host)
	for _, h := range c.opt.DataplaneAllowedHosts {
		allowed = allowed || strings.EqualFold(u.Host, h) || strings.EqualFold(u.Hostname(), h)
	}
	// The connector's own pull proxy may be advertised under a name only its network knows (a Docker
	// service name): it is the connector we already talk to, so read it at the configured base URL.
	if !allowed && strings.HasPrefix(u.Path, dataplaneProxyPrefix) {
		u.Scheme, u.Host, allowed = c.base.Scheme, c.base.Host, true
	}
	if !allowed {
		return "", core.Errf(core.CodeUpstream, "ingress host %s is not allowed", u.Host).
			WithHint("add it to connector.dataplane_allowed_hosts if it is legitimate")
	}
	if p := strings.Trim(req.Path, "/"); p != "" {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + p
	}
	q := u.Query()
	for k, v := range req.Params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
