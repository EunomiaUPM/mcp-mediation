package core

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
)

// Peers resolves provider aliases or DIDs to a DID plus DSP address.
type Peers struct {
	conn Connector
	log  *slog.Logger

	mu     sync.RWMutex
	config []Peer
	// derived marks peers whose DSP address came from their URL, not from an explicit dsp_address.
	derived map[int]bool
}

func NewPeers(conn Connector, log *slog.Logger, cfg []Peer) *Peers {
	ps := make([]Peer, len(cfg))
	copy(ps, cfg)
	derived := map[int]bool{}
	for i := range ps {
		ps[i].URL = strings.TrimRight(ps[i].URL, "/")
		if ps[i].DSPAddress == "" && ps[i].URL != "" {
			ps[i].DSPAddress = ps[i].URL + "/dsp/current"
			derived[i] = true
		}
	}
	return &Peers{conn: conn, log: log, config: ps, derived: derived}
}

// ResolveDIDs fills empty DIDs from <url>/.well-known/did.json; failures are retried on next use.
func (p *Peers) ResolveDIDs(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.config {
		if p.config[i].DID != "" || p.config[i].URL == "" {
			continue
		}
		did, err := p.conn.ResolveDID(ctx, p.config[i].URL)
		if err != nil {
			p.log.Warn("peer DID not resolved yet", "alias", p.config[i].Alias, "error", err)
			continue
		}
		p.config[i].DID = did
		p.log.Info("peer DID resolved", "alias", p.config[i].Alias, "did", shortDID(did))
	}
}

// Configured returns the configured peers, resolving missing DIDs first.
func (p *Peers) Configured(ctx context.Context) []Peer {
	p.mu.RLock()
	missing := false
	for _, c := range p.config {
		if c.DID == "" {
			missing = true
		}
	}
	p.mu.RUnlock()
	if missing {
		p.ResolveDIDs(ctx)
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Peer, len(p.config))
	copy(out, p.config)
	return out
}

// connectorAddress prefers the DSP address the connector registered for an onboarded peer when the
// configured one was only derived from its URL: that URL is how this server reaches the peer, which
// may differ from how the connector does (e.g. 127.0.0.1 on the host vs a Docker service name).
func (p *Peers) connectorAddress(ctx context.Context, c Peer, idx int) Peer {
	p.mu.RLock()
	derived := p.derived[idx]
	p.mu.RUnlock()
	if !derived {
		return c
	}
	mates, err := p.conn.KnownParticipants(ctx)
	if err != nil {
		return c
	}
	for _, m := range mates {
		if m.ID == c.DID && m.URL != "" {
			c.DSPAddress = dspFromGate(m.URL)
			break
		}
	}
	return c
}

// Resolve turns an alias, a DID or "" (single configured peer) into a usable peer.
func (p *Peers) Resolve(ctx context.Context, ref string) (Peer, error) {
	peers := p.Configured(ctx)
	ref = strings.TrimSpace(ref)
	if ref == "" {
		if len(peers) == 1 && peers[0].DID != "" {
			return p.connectorAddress(ctx, peers[0], 0), nil
		}
		return Peer{}, Errf(CodeInvalidArgument, "provider is required").
			WithHint("call list_providers and pass an alias or DID")
	}
	for i, c := range peers {
		if strings.EqualFold(c.Alias, ref) || c.DID == ref {
			if c.DID == "" {
				return Peer{}, Errf(CodeConnectorUnavailable, "DID of provider %q could not be resolved from %s", c.Alias, c.URL)
			}
			return p.connectorAddress(ctx, c, i), nil
		}
	}
	if strings.HasPrefix(ref, "did:") {
		// A DID known by the connector but not in config: its DSP address comes from the mates registry.
		parts, err := p.conn.KnownParticipants(ctx)
		if err == nil {
			for _, m := range parts {
				if m.ID == ref && m.URL != "" {
					return Peer{DID: ref, DSPAddress: dspFromGate(m.URL)}, nil
				}
			}
		}
		return Peer{}, Errf(CodeProviderUnknown, "provider %s is not configured nor onboarded", shortDID(ref))
	}
	return Peer{}, Errf(CodeProviderUnknown, "unknown provider %q", ref).WithHint("call list_providers")
}

// dspFromGate derives the DSP base from a mate URL such as http://host:1200/api/v1/gate/access.
func dspFromGate(u string) string {
	if i := strings.Index(u, "/api/"); i > 0 {
		u = u[:i]
	}
	return strings.TrimRight(u, "/") + "/dsp/current"
}

// ProviderView is one entry of list_providers.
type ProviderView struct {
	Alias       string `json:"alias,omitempty"`
	DID         string `json:"did"`
	Nick        string `json:"nick,omitempty"`
	DSPAddress  string `json:"dsp_address,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	Onboarded   bool   `json:"onboarded"`
}

// List merges configured peers with the participants the connector has onboarded.
func (p *Peers) List(ctx context.Context, query string) ([]ProviderView, error) {
	mates, err := p.conn.KnownParticipants(ctx)
	if err != nil {
		return nil, err
	}
	byDID := map[string]*ProviderView{}
	var out []*ProviderView
	derived := map[string]bool{}
	for i, c := range p.Configured(ctx) {
		p.mu.RLock()
		if p.derived[i] && c.DID != "" {
			derived[c.DID] = true
		}
		p.mu.RUnlock()
		v := &ProviderView{Alias: c.Alias, DID: c.DID, DSPAddress: c.DSPAddress, Description: c.Description, Source: "config"}
		out = append(out, v)
		if c.DID != "" {
			byDID[c.DID] = v
		}
	}
	for _, m := range mates {
		// Authorities (issuers such as Heimdall) are mates but never data providers.
		if m.Me || strings.EqualFold(m.Type, "authority") {
			continue
		}
		if v, ok := byDID[m.ID]; ok {
			v.Source, v.Onboarded, v.Nick = "both", true, m.Nick
			if derived[m.ID] && m.URL != "" {
				v.DSPAddress = dspFromGate(m.URL)
			}
			continue
		}
		v := &ProviderView{DID: m.ID, Nick: m.Nick, DSPAddress: dspFromGate(m.URL), Source: "mates", Onboarded: true}
		out = append(out, v)
		byDID[m.ID] = v
	}
	q := strings.ToLower(strings.TrimSpace(query))
	res := make([]ProviderView, 0, len(out))
	for _, v := range out {
		if q != "" && !strings.Contains(strings.ToLower(v.Alias+" "+v.Nick+" "+v.DID+" "+v.Description), q) {
			continue
		}
		res = append(res, *v)
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].Source == "both" && res[j].Source != "both" })
	return res, nil
}

func shortDID(did string) string {
	if len(did) > 48 {
		return did[:48] + "…"
	}
	return did
}
