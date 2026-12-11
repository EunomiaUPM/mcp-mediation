package dsagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

const (
	eunomiaContext  = "https://w3id.org/eunomia/v1/context.jsonld"
	routeCatalogRPC = "/dsp/current/catalog/rpc/setup-catalog-request"
	routeDatasetRPC = "/dsp/current/catalog/rpc/setup-dataset-request"
)

type rpcResult struct {
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
}

func (c *Client) PeerCatalog(ctx context.Context, peer core.Peer, noCache bool) (core.Catalog, error) {
	body := map[string]any{
		"@context":            eunomiaContext,
		"@type":               "RpcCatalogRequestMessage",
		"associatedAgentPeer": peer.DID,
		"noCache":             noCache,
	}
	var res rpcResult
	if _, err := c.call(ctx, request{method: http.MethodPost, route: routeCatalogRPC,
		url: c.path(routeCatalogRPC), body: body}, &res); err != nil {
		return core.Catalog{}, err
	}
	return parseCatalog(res.Response), nil
}

func parseCatalog(raw json.RawMessage) core.Catalog {
	var n node
	_ = json.Unmarshal(raw, &n)
	cat := core.Catalog{ID: n.id(), Title: n.str("title")}
	for _, s := range n.nodes("service") {
		if u := s.str("endpointURL"); u != "" {
			cat.DSPAddress = u
			break
		}
	}
	services := map[string]core.DataService{}
	for _, s := range n.nodes("service") {
		ds := parseService(s)
		services[ds.ID] = ds
	}
	for _, d := range n.nodes("dataset") {
		cat.Datasets = append(cat.Datasets, parseDataset(d, services))
	}
	// Nested catalogs (DSP 6.3.1 catalog of catalogs) contribute their datasets too.
	for _, sub := range n.nodes("catalog") {
		for _, d := range sub.nodes("dataset") {
			cat.Datasets = append(cat.Datasets, parseDataset(d, services))
		}
	}
	return cat
}

func parseService(s node) core.DataService {
	return core.DataService{ID: s.id(), Title: s.str("title"), EndpointURL: s.str("endpointURL"),
		EndpointDescription: s.str("endpointDescription")}
}

func parseDataset(d node, services map[string]core.DataService) core.Dataset {
	ds := core.Dataset{
		ID: d.id(), Title: d.str("title"), Description: d.str("description"),
		Keywords: d.strs("keyword"), Themes: d.strs("theme"),
		Issued: d.str("issued"), Modified: d.str("modified"), Creator: d.str("creator", "publisher"),
		Visualization: d.visualization(),
	}
	for _, p := range d.nodes("hasPolicy") {
		ds.Offers = append(ds.Offers, parseOffer(p, ds.ID))
	}
	for _, dist := range d.nodes("distribution") {
		ds.Distributions = append(ds.Distributions, parseDistribution(dist, services))
	}
	return ds
}

func parseDistribution(dist node, services map[string]core.DataService) core.Distribution {
	out := core.Distribution{ID: dist.id(), Title: dist.str("title"), Format: dist.str("format"),
		Visualization: dist.visualization()}
	out.Pull = strings.Contains(strings.ToLower(out.Format), "pull")
	if acc := dist.nodes("accessService"); len(acc) > 0 {
		s := parseService(acc[0])
		if known, ok := services[s.ID]; ok && s.EndpointURL == "" {
			s = known
		}
		out.AccessService = s
	}
	return out
}

func parseOffer(p node, target string) core.Offer {
	o := core.Offer{ID: p.id(), Target: firstNonEmpty(p.str("target"), target)}
	raw, _ := json.Marshal(p)
	o.Raw = raw
	o.Permission = p.raw("permission")
	if len(o.Permission) == 0 {
		o.Permission = json.RawMessage(`[{"action":"use"}]`)
	}
	var constraints []string
	for _, perm := range p.nodes("permission") {
		if a := perm.str("action"); a != "" {
			o.Actions = append(o.Actions, strings.TrimPrefix(a, "odrl:"))
		}
		for _, cn := range perm.nodes("constraint") {
			left, op, right := cn.str("leftOperand"), cn.str("operator"), cn.str("rightOperand")
			if left != "" {
				constraints = append(constraints, strings.TrimSpace(strings.TrimPrefix(left, "odrl:")+" "+
					strings.TrimPrefix(op, "odrl:")+" "+right))
			}
		}
	}
	for _, kind := range []string{"prohibition", "obligation"} {
		if n := len(p.nodes(kind)); n > 0 {
			constraints = append(constraints, strconv.Itoa(n)+" "+kind+"(s)")
		}
	}
	o.Constraints = strings.Join(constraints, "; ")
	if o.Constraints == "" {
		o.Constraints = "no constraints"
	}
	return o
}

func (c *Client) PeerDataset(ctx context.Context, peer core.Peer, datasetID string) (core.Dataset, error) {
	body := map[string]any{
		"@context":            eunomiaContext,
		"@type":               "RpcDatasetRequestMessage",
		"associatedAgentPeer": peer.DID,
		"dataset":             datasetID,
	}
	var res rpcResult
	if _, err := c.call(ctx, request{method: http.MethodPost, route: routeDatasetRPC,
		url: c.path(routeDatasetRPC), body: body}, &res); err != nil {
		return core.Dataset{}, err
	}
	var n node
	if err := json.Unmarshal(res.Response, &n); err != nil || n.id() == "" {
		return core.Dataset{}, core.Errf(core.CodeNotFound, "dataset %s not found at the provider", datasetID)
	}
	return parseDataset(n, map[string]core.DataService{}), nil
}

const catalogAPI = "/api/v1/catalog-agent"

func (c *Client) LocalDatasets(ctx context.Context, page core.PageReq) (core.Page[core.Dataset], error) {
	q := url.Values{}
	if page.Limit > 0 {
		q.Set("limit", strconv.Itoa(min(page.Limit, 100)))
	}
	if page.Cursor != "" {
		q.Set("cursor", page.Cursor)
	}
	resp, err := c.call(ctx, request{method: http.MethodGet, route: catalogAPI + "/datasets",
		url: c.path(catalogAPI+"/datasets") + "?" + q.Encode()}, nil)
	if err != nil {
		return core.Page[core.Dataset]{}, err
	}
	out := core.Page[core.Dataset]{NextCursor: resp.header.Get("x-next-cursor")}
	out.Total, _ = strconv.Atoi(resp.header.Get("x-total-count"))
	for _, n := range graph(resp.body) {
		out.Items = append(out.Items, parseDataset(n, nil))
	}
	return out, nil
}

// LocalDataset assembles a dataset of this connector's own catalog from the catalog admin API.
func (c *Client) LocalDataset(ctx context.Context, datasetID string) (core.Dataset, error) {
	resp, err := c.call(ctx, request{method: http.MethodGet, route: catalogAPI + "/datasets/{id}",
		url: c.path(catalogAPI+"/datasets/%s", datasetID)}, nil)
	if err != nil {
		return core.Dataset{}, err
	}
	var n node
	_ = json.Unmarshal(resp.body, &n)
	ds := parseDataset(n, nil)

	if dresp, err := c.call(ctx, request{method: http.MethodGet, route: catalogAPI + "/distributions/dataset/{id}",
		url: c.path(catalogAPI+"/distributions/dataset/%s", datasetID)}, nil); err == nil {
		services := map[string]core.DataService{}
		for _, d := range graph(dresp.body) {
			dist := parseDistribution(d, services)
			if dist.AccessService.ID != "" {
				if s, ok := services[dist.AccessService.ID]; ok {
					dist.AccessService = s
				} else if sresp, err := c.call(ctx, request{method: http.MethodGet, route: catalogAPI + "/data-services/{id}",
					url: c.path(catalogAPI+"/data-services/%s", dist.AccessService.ID)}, nil); err == nil {
					var sn node
					_ = json.Unmarshal(sresp.body, &sn)
					s := parseService(sn)
					services[s.ID] = s
					dist.AccessService = s
				}
			}
			ds.Distributions = append(ds.Distributions, dist)
		}
	}
	if presp, err := c.call(ctx, request{method: http.MethodGet, route: catalogAPI + "/odrl-policies",
		url: c.path(catalogAPI+"/odrl-policies") + "?entity=" + url.QueryEscape(datasetID) + "&limit=50"}, nil); err == nil {
		var page struct {
			Items []struct {
				ID        string `json:"id"`
				OdrlOffer node   `json:"odrlOffer"`
			} `json:"items"`
		}
		_ = json.Unmarshal(presp.body, &page)
		for _, p := range page.Items {
			o := parseOffer(p.OdrlOffer, datasetID)
			o.ID = p.ID
			ds.Offers = append(ds.Offers, o)
		}
	}
	return ds, nil
}

func (c *Client) KnownParticipants(ctx context.Context) ([]core.Participant, error) {
	var page struct {
		Items []struct {
			ID   string `json:"participant_id"`
			Nick string `json:"participant_nick"`
			Type string `json:"participant_type"`
			URL  string `json:"base_url"`
			Me   bool   `json:"is_me"`
		} `json:"items"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "/api/v1/mates/all",
		url: c.path("/api/v1/mates/all")}, &page); err != nil {
		return nil, err
	}
	out := make([]core.Participant, 0, len(page.Items))
	for _, m := range page.Items {
		out = append(out, core.Participant{ID: m.ID, Nick: m.Nick, URL: m.URL, Type: m.Type, Me: m.Me})
	}
	return out, nil
}

// ResolveDID reads the DID a ds-agent publishes at <base>/.well-known/did.json.
func (c *Client) ResolveDID(ctx context.Context, baseURL string) (string, error) {
	var doc struct {
		ID string `json:"id"`
	}
	if _, err := c.call(ctx, request{method: http.MethodGet, route: "{peer}/.well-known/did.json", noAuth: true,
		url: strings.TrimRight(baseURL, "/") + "/.well-known/did.json"}, &doc); err != nil {
		return "", err
	}
	if doc.ID == "" {
		return "", core.Errf(core.CodeUpstream, "%s/.well-known/did.json has no id", baseURL)
	}
	return doc.ID, nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
