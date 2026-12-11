package dsagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

const (
	negAPI         = "/api/v1/negotiation-agent"
	routeNegInit   = "/dsp/current/negotiations/rpc/setup-request-init"
	routeNegVerify = "/dsp/current/negotiations/rpc/setup-verification"
	routeNegAccept = "/dsp/current/negotiations/rpc/setup-acceptance"
)

type processView struct {
	ID             string          `json:"id"`
	Role           string          `json:"role"`
	State          string          `json:"state"`
	StateAttribute string          `json:"stateAttribute"`
	Correlation    correlation     `json:"correlation"`
	ErrorDetails   json.RawMessage `json:"errorDetails"`
	StateMetadata  struct {
		Reason []string `json:"reason"`
		Code   string   `json:"code"`
	} `json:"stateMetadata"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type correlation struct {
	ConsumerPID       string `json:"consumerPid"`
	ProviderPID       string `json:"providerPid"`
	AgreementID       string `json:"agreementId"`
	PeerParticipantID string `json:"peerParticipantId"`
}

func (p processView) negotiation() core.Negotiation {
	return core.Negotiation{ID: p.ID, State: strings.ToUpper(p.State), Role: p.Role, PeerID: p.Correlation.PeerParticipantID,
		ConsumerPID: p.Correlation.ConsumerPID, ProviderPID: p.Correlation.ProviderPID,
		Error: errorText(p.ErrorDetails), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func errorText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var n node
	if json.Unmarshal(raw, &n) == nil {
		if s := strings.Join(nonEmpty(n.str("code"), strings.Join(n.strs("reason"), "; "), n.str("message")), ": "); s != "" {
			return s
		}
	}
	return strings.Trim(string(raw), `"`)
}

func (c *Client) RequestContract(ctx context.Context, peer core.Peer, offer core.Offer) (core.Negotiation, error) {
	offerBody := map[string]any{
		"@id":        offer.ID,
		"@type":      "Offer",
		"target":     offer.Target,
		"permission": json.RawMessage(offer.Permission),
	}
	body := map[string]any{
		"@context":            eunomiaContext,
		"@type":               "RpcNegotiationRequestInitMessage",
		"associatedAgentPeer": peer.DID,
		"providerAddress":     peer.DSPAddress,
		"offer":               offerBody,
	}
	var res struct {
		Model processView `json:"negotiationAgentModel"`
	}
	if _, err := c.call(ctx, request{method: http.MethodPost, route: routeNegInit, url: c.path(routeNegInit), body: body}, &res); err != nil {
		return core.Negotiation{}, err
	}
	if res.Model.ID == "" {
		return core.Negotiation{}, core.Errf(core.CodeUpstream, "the ds-agent did not return a negotiation id")
	}
	return res.Model.negotiation(), nil
}

func (c *Client) GetNegotiation(ctx context.Context, id string) (core.Negotiation, error) {
	var p processView
	if _, err := c.call(ctx, request{method: http.MethodGet, route: negAPI + "/negotiation-processes/{id}",
		url: c.path(negAPI+"/negotiation-processes/%s", id)}, &p); err != nil {
		return core.Negotiation{}, err
	}
	return p.negotiation(), nil
}

func (c *Client) rpcByID(ctx context.Context, route, typ, id string, extra map[string]any) error {
	body := map[string]any{"@context": eunomiaContext, "@type": typ, "@id": id}
	for k, v := range extra {
		body[k] = v
	}
	_, err := c.call(ctx, request{method: http.MethodPost, route: route, url: c.path(route), body: body}, nil)
	return err
}

func (c *Client) VerifyAgreement(ctx context.Context, negotiationID string) error {
	return c.rpcByID(ctx, routeNegVerify, "RpcNegotiationVerificationMessage", negotiationID, nil)
}

func (c *Client) AcceptOffer(ctx context.Context, negotiationID string) error {
	return c.rpcByID(ctx, routeNegAccept, "RpcNegotiationAcceptanceMessage", negotiationID, nil)
}

// TagNegotiation stores who initiated the process (eunomia:agent) in its local properties.
func (c *Client) TagNegotiation(ctx context.Context, negotiationID string, props map[string]any) error {
	_, err := c.call(ctx, request{method: http.MethodPut, route: negAPI + "/negotiation-processes/{id}",
		url: c.path(negAPI+"/negotiation-processes/%s", negotiationID), body: map[string]any{"properties": props}}, nil)
	return err
}

type agreementView struct {
	ID                    string    `json:"id"`
	ProcessID             string    `json:"negotiationAgentProcessId"`
	ConsumerParticipantID string    `json:"consumerParticipantId"`
	ProviderParticipantID string    `json:"providerParticipantId"`
	Target                string    `json:"target"`
	State                 string    `json:"state"`
	CreatedAt             time.Time `json:"createdAt"`
}

func (a agreementView) agreement() core.Agreement {
	return core.Agreement{ID: a.ID, DatasetID: a.Target, ProviderDID: a.ProviderParticipantID, State: a.State,
		NegotiationID: a.ProcessID, CreatedAt: a.CreatedAt}
}

type agreementPage struct {
	Items      []agreementView `json:"items"`
	NextCursor string          `json:"nextCursor"`
	Total      int             `json:"total"`
}

func (c *Client) AgreementForNegotiation(ctx context.Context, negotiationID string) (core.Agreement, error) {
	resp, err := c.call(ctx, request{method: http.MethodGet, route: negAPI + "/agreements/process/{id}",
		url: c.path(negAPI+"/agreements/process/%s", negotiationID)}, nil)
	if err != nil {
		return core.Agreement{}, err
	}
	var page agreementPage
	if json.Unmarshal(resp.body, &page) != nil || len(page.Items) == 0 {
		var one agreementView
		if json.Unmarshal(resp.body, &one) == nil && one.ID != "" {
			return one.agreement(), nil
		}
		return core.Agreement{}, core.Errf(core.CodeNotFound, "negotiation %s has no agreement yet", negotiationID)
	}
	return page.Items[0].agreement(), nil
}

func (c *Client) GetAgreement(ctx context.Context, id string) (core.Agreement, error) {
	var a agreementView
	if _, err := c.call(ctx, request{method: http.MethodGet, route: negAPI + "/agreements/{id}",
		url: c.path(negAPI+"/agreements/%s", id)}, &a); err != nil {
		return core.Agreement{}, err
	}
	return a.agreement(), nil
}

func (c *Client) ListAgreements(ctx context.Context, f core.AgreementFilter, page core.PageReq) (core.Page[core.Agreement], error) {
	q := url.Values{}
	if page.Limit > 0 {
		q.Set("limit", strconv.Itoa(page.Limit))
	}
	if page.Cursor != "" {
		q.Set("cursor", page.Cursor)
	}
	var p agreementPage
	if _, err := c.call(ctx, request{method: http.MethodGet, route: negAPI + "/agreements",
		url: c.path(negAPI+"/agreements") + "?" + q.Encode()}, &p); err != nil {
		return core.Page[core.Agreement]{}, err
	}
	out := core.Page[core.Agreement]{Total: p.Total, NextCursor: p.NextCursor}
	for _, a := range p.Items {
		out.Items = append(out.Items, a.agreement())
	}
	return out, nil
}

func (c *Client) NegotiationHistory(ctx context.Context, negotiationID string) ([]core.HistoryEntry, error) {
	resp, err := c.call(ctx, request{method: http.MethodGet, route: negAPI + "/negotiation-messages/process/{id}",
		url: c.path(negAPI+"/negotiation-messages/process/%s", negotiationID)}, nil)
	if err != nil {
		return nil, err
	}
	var page struct {
		Items []struct {
			MessageType string    `json:"messageType"`
			Type        string    `json:"type"`
			Direction   string    `json:"direction"`
			CreatedAt   time.Time `json:"createdAt"`
			OccurredAt  time.Time `json:"occurredAt"`
			From        string    `json:"stateTransitionFrom"`
			To          string    `json:"stateTransitionTo"`
		} `json:"items"`
	}
	_ = json.Unmarshal(resp.body, &page)
	out := make([]core.HistoryEntry, 0, len(page.Items))
	for _, m := range page.Items {
		t := firstNonEmpty(m.MessageType, m.Type)
		if m.Direction != "" {
			t = m.Direction + " " + t
		}
		if m.To != "" {
			t += " (" + m.From + " -> " + m.To + ")"
		}
		at := m.OccurredAt
		if at.IsZero() {
			at = m.CreatedAt
		}
		out = append(out, core.HistoryEntry{Type: t, At: at})
	}
	// Chronological order, oldest first.
	slices.SortStableFunc(out, func(a, b core.HistoryEntry) int { return a.At.Compare(b.At) })
	return out, nil
}
