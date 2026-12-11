// Package fakeagent is a stateful stand-in for a consumer ds-agent talking to one provider, with a mock data service
// behind its dataplane proxy. It drives conformance tests, the demo and GUI development without the real stack.
package fakeagent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ConsumerDID  = "did:web:consumer.fake"
	ProviderDID  = "did:web:provider.fake"
	AuthorityDID = "did:web:authority.fake"

	DatasetWeather   = "urn:dataset:weather"
	DatasetTraffic   = "urn:dataset:traffic"
	DatasetTransport = "urn:dataset:transport"
	DatasetRestrict  = "urn:dataset:restricted"
	DatasetCounter   = "urn:dataset:counter-offer"
)

// Decision is what the simulated provider does with a contract request.
type Decision string

const (
	Agree     Decision = "agree"
	Terminate Decision = "terminate"
	Offer     Decision = "offer" // the provider sends an offer the consumer must accept
	Never     Decision = "never" // the provider never answers
)

type Options struct {
	Token      string              // bearer required on API routes; empty disables auth
	AgreeAfter int                 // negotiation reads before the provider decides (default 1)
	StartAfter int                 // transfer reads before STARTED (default 1)
	Decisions  map[string]Decision // per dataset; default Agree
	Rows       int                 // rows served by the mock data service (default 50)
}

type negotiation struct {
	ID, DatasetID, OfferID, State string
	Reads                         int
	Properties                    map[string]any
	History                       []string
	Created, Updated              time.Time
}

type transfer struct {
	ID, AgreementID, Format, State string
	Reads                          int
	Properties                     map[string]any
	DataplaneID, Token             string
}

type Agent struct {
	opts    Options
	mu      sync.Mutex
	seq     int
	negs    map[string]*negotiation
	agrs    map[string]string // agreement id -> negotiation id
	trs     map[string]*transfer
	healthy atomic.Bool
	calls   atomic.Int64
	trace   atomic.Value // last traceparent header seen
	pathsMu sync.Mutex
	paths   map[string]bool
}

func New(o Options) *Agent {
	if o.AgreeAfter <= 0 {
		o.AgreeAfter = 1
	}
	if o.StartAfter <= 0 {
		o.StartAfter = 1
	}
	if o.Rows <= 0 {
		o.Rows = 50
	}
	if o.Decisions == nil {
		o.Decisions = map[string]Decision{DatasetRestrict: Terminate, DatasetCounter: Offer}
	}
	a := &Agent{opts: o, negs: map[string]*negotiation{}, agrs: map[string]string{}, trs: map[string]*transfer{}}
	a.healthy.Store(true)
	return a
}

// SetHealthy flips /health, to exercise the connector state machine.
func (a *Agent) SetHealthy(ok bool) { a.healthy.Store(ok) }

// Calls counts requests served, to check that a rejected tool call never reached the ds-agent.
func (a *Agent) Calls() int64 { return a.calls.Load() }

// Requests lists the distinct "METHOD path" pairs served.
func (a *Agent) Requests() []string {
	a.pathsMu.Lock()
	defer a.pathsMu.Unlock()
	out := make([]string, 0, len(a.paths))
	for p := range a.paths {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// LastTraceparent is the W3C traceparent of the last request, to check propagation.
func (a *Agent) LastTraceparent() string {
	s, _ := a.trace.Load().(string)
	return s
}

// Negotiation returns the stored properties of a negotiation, for checking the eunomia:agent tag.
func (a *Agent) Negotiation(id string) (state string, props map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n, ok := a.negs[id]; ok {
		return n.State, n.Properties
	}
	return "", nil
}

func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	open := func(p string, h http.HandlerFunc) { mux.HandleFunc(p, h) }
	auth := func(p string, h http.HandlerFunc) {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if a.opts.Token != "" && r.Header.Get("Authorization") != "Bearer "+a.opts.Token {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized", "error_code": 4010})
				return
			}
			h(w, r)
		})
	}
	open("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		if !a.healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("OK")) //nolint:errcheck
	})
	open("GET /health/circuits", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"circuits": []any{}, "status": "ok"})
	})
	open("GET /.well-known/dspace-version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"protocolVersions": []any{map[string]any{"binding": "HTTPS", "path": "/dsp/current", "version": "2025-1"}}})
	})
	open("GET /.well-known/did.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"id": ConsumerDID})
	})
	auth("GET /api/v1/mates/all", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": []any{
			map[string]any{"participant_id": ProviderDID, "participant_nick": "provider", "participant_type": "Agent",
				"base_url": "http://provider.fake:1200/api/v1/gate/access"},
			map[string]any{"participant_id": AuthorityDID, "participant_nick": "authority", "participant_type": "Authority",
				"base_url": "http://authority.fake:1500/api/v1/gate/access"},
		}})
	})
	auth("GET /api/v1/mates/myself", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"participant_id": ConsumerDID, "participant_nick": "consumer"})
	})
	auth("POST /dsp/current/catalog/rpc/setup-catalog-request", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["associatedAgentPeer"] != ProviderDID {
			writeJSON(w, http.StatusBadGateway, map[string]any{"message": "Provider Error", "details": "no GNAP token for peer"})
			return
		}
		writeJSON(w, 200, map[string]any{"request": req, "response": catalog()})
	})
	auth("POST /dsp/current/catalog/rpc/setup-dataset-request", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, d := range catalog()["dataset"].([]any) {
			if d.(map[string]any)["@id"] == req["dataset"] {
				writeJSON(w, 200, map[string]any{"request": req, "response": d})
				return
			}
		}
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
	})
	auth("GET /api/v1/catalog-agent/datasets", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("x-total-count", "0")
		writeJSON(w, 200, map[string]any{"@graph": []any{}})
	})
	auth("GET /api/v1/catalog-agent/datasets/{id}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
	})

	auth("POST /dsp/current/negotiations/rpc/setup-request-init", a.negInit)
	auth("POST /dsp/current/negotiations/rpc/setup-verification", a.negRPC("AGREED", "VERIFIED"))
	auth("POST /dsp/current/negotiations/rpc/setup-acceptance", a.negRPC("OFFERED", "ACCEPTED"))
	auth("GET /api/v1/negotiation-agent/negotiation-processes/{id}", a.negGet)
	auth("PUT /api/v1/negotiation-agent/negotiation-processes/{id}", a.negPut)
	auth("GET /api/v1/negotiation-agent/negotiation-messages/process/{id}", a.negHistory)
	auth("GET /api/v1/negotiation-agent/agreements", a.agrList)
	auth("GET /api/v1/negotiation-agent/agreements/{id}", a.agrGet)
	auth("GET /api/v1/negotiation-agent/agreements/process/{id}", a.agrByProcess)

	auth("POST /dsp/current/transfers/rpc/setup-request", a.trRequest)
	auth("POST /dsp/current/transfers/bff-rpc/setup-request", a.trRequest)
	auth("POST /dsp/current/transfers/rpc/setup-completion", a.trRPC("COMPLETED"))
	auth("POST /dsp/current/transfers/rpc/setup-termination", a.trRPC("TERMINATED"))
	auth("GET /api/v1/transfer-agent/transfer-processes/{id}", a.trGet)
	auth("PUT /api/v1/transfer-agent/transfer-processes/{id}", a.trPut)
	auth("GET /api/v1/transfer-agent/dataplane/dataplane-processes/{id}/{action}", a.dataplane)
	open("/dataplane/proxy/{dp}", a.proxy)
	open("/dataplane/proxy/{dp}/{path...}", a.proxy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.calls.Add(1)
		a.pathsMu.Lock()
		if a.paths == nil {
			a.paths = map[string]bool{}
		}
		a.paths[r.Method+" "+r.URL.Path] = true
		a.pathsMu.Unlock()
		if tp := r.Header.Get("traceparent"); tp != "" {
			a.trace.Store(tp)
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *Agent) next(kind string) string {
	a.seq++
	return fmt.Sprintf("urn:%s:%04d", kind, a.seq)
}

func (a *Agent) negInit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Peer  string `json:"associatedAgentPeer"`
		Offer struct {
			ID     string `json:"@id"`
			Target string `json:"target"`
		} `json:"offer"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Peer != ProviderDID || req.Offer.ID == "" {
		writeJSON(w, 400, map[string]any{"code": "400", "reason": []string{"unknown peer or empty offer"}})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	target := req.Offer.Target
	if target == "" {
		target = datasetOfOffer(req.Offer.ID)
	}
	now := time.Now().UTC()
	n := &negotiation{ID: a.next("negotiation-process"), DatasetID: target, OfferID: req.Offer.ID, State: "REQUESTED",
		Created: now, Updated: now, History: []string{"ContractRequestMessage"}}
	a.negs[n.ID] = n
	writeJSON(w, 200, map[string]any{"negotiationAgentModel": a.negView(n)})
}

// advance moves a negotiation one step as the provider would, on each consumer read.
func (a *Agent) advance(n *negotiation) {
	n.Reads++
	decision := a.opts.Decisions[n.DatasetID]
	if decision == "" {
		decision = Agree
	}
	switch n.State {
	case "REQUESTED":
		if n.Reads < a.opts.AgreeAfter {
			return
		}
		switch decision {
		case Agree:
			n.State = "AGREED"
			n.History = append(n.History, "ContractAgreementMessage")
		case Offer:
			n.State = "OFFERED"
			n.History = append(n.History, "ContractOfferMessage")
		case Terminate:
			n.State = "TERMINATED"
			n.History = append(n.History, "ContractNegotiationTerminationMessage")
		}
	case "ACCEPTED":
		n.State = "AGREED"
		n.History = append(n.History, "ContractAgreementMessage")
	case "VERIFIED":
		n.State = "FINALIZED"
		n.History = append(n.History, "ContractNegotiationEventMessage:finalized")
		a.agrs["urn:agreement:"+strings.TrimPrefix(n.ID, "urn:negotiation-process:")] = n.ID
	}
	n.Updated = time.Now().UTC()
}

func (a *Agent) negView(n *negotiation) map[string]any {
	v := map[string]any{"id": n.ID, "role": "Consumer", "state": n.State, "createdAt": n.Created, "updatedAt": n.Updated,
		"properties": n.Properties, "correlation": map[string]any{"consumerPid": n.ID, "providerPid": strings.Replace(n.ID, "negotiation-process", "provider-process", 1),
			"peerParticipantId": ProviderDID}}
	if n.State == "TERMINATED" {
		v["errorDetails"] = map[string]any{"code": "policy", "reason": []string{"the provider rejected the request"}}
	}
	return v
}

func (a *Agent) negGet(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.negs[r.PathValue("id")]
	if !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	a.advance(n)
	writeJSON(w, 200, a.negView(n))
}

func (a *Agent) negPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.negs[r.PathValue("id")]
	if !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	n.Properties = body.Properties
	writeJSON(w, 200, a.negView(n))
}

func (a *Agent) negRPC(from, to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID string `json:"@id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		n, ok := a.negs[body.ID]
		if !ok || n.State != from {
			writeJSON(w, 400, map[string]any{"code": "400", "reason": []string{"invalid state transition"}})
			return
		}
		n.State = to
		n.History = append(n.History, map[string]string{"VERIFIED": "ContractAgreementVerificationMessage", "ACCEPTED": "ContractNegotiationEventMessage:accepted"}[to])
		writeJSON(w, 200, map[string]any{"request": body, "response": map[string]any{"@id": n.ID}})
	}
}

func (a *Agent) negHistory(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.negs[r.PathValue("id")]
	if !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	items := []any{}
	for i, m := range n.History {
		dir := "OUTGOING"
		if i%2 == 1 {
			dir = "INCOMING"
		}
		items = append(items, map[string]any{"messageType": m, "direction": dir, "createdAt": n.Created.Add(time.Duration(i) * time.Second)})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *Agent) agreement(id string) map[string]any {
	n := a.negs[a.agrs[id]]
	return map[string]any{"id": id, "negotiationAgentProcessId": n.ID, "consumerParticipantId": ConsumerDID,
		"providerParticipantId": ProviderDID, "target": n.DatasetID, "state": "ACTIVE", "createdAt": n.Updated}
}

func (a *Agent) agrList(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, 0, len(a.agrs))
	for id := range a.agrs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	items := []any{}
	for _, id := range ids {
		items = append(items, a.agreement(id))
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": len(items)})
}

func (a *Agent) agrGet(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.agrs[r.PathValue("id")]; !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	writeJSON(w, 200, a.agreement(r.PathValue("id")))
}

func (a *Agent) agrByProcess(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items := []any{}
	for id, nid := range a.agrs {
		if nid == r.PathValue("id") {
			items = append(items, a.agreement(id))
		}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *Agent) trRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Peer        string `json:"associatedAgentPeer"`
		AgreementID string `json:"agreementId"`
		Format      string `json:"format"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.agrs[req.AgreementID]; !ok || req.Peer != ProviderDID {
		writeJSON(w, 400, map[string]any{"code": "400", "reason": []string{"unknown agreement"}})
		return
	}
	t := &transfer{ID: a.next("transfer-process"), AgreementID: req.AgreementID, Format: req.Format, State: "REQUESTED"}
	a.trs[t.ID] = t
	writeJSON(w, 200, map[string]any{"transferAgentModel": a.trView(t)})
}

func (a *Agent) trView(t *transfer) map[string]any {
	return map[string]any{"id": t.ID, "role": "Consumer", "state": t.State,
		"correlation": map[string]any{"agreementId": t.AgreementID, "peerParticipantId": ProviderDID},
		"properties":  map[string]any{"format": t.Format}}
}

func (a *Agent) trGet(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.trs[r.PathValue("id")]
	if !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	t.Reads++
	if t.State == "REQUESTED" && t.Reads >= a.opts.StartAfter {
		t.State = "STARTED"
		t.DataplaneID = strings.Replace(t.ID, "transfer-process", "dataplane-transfer", 1)
		t.Token = fmt.Sprintf("pull-token-%s-%d", t.DataplaneID, time.Now().UnixNano())
	}
	writeJSON(w, 200, a.trView(t))
}

func (a *Agent) trPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.trs[r.PathValue("id")]
	if !ok {
		writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
		return
	}
	t.Properties = body.Properties
	writeJSON(w, 200, a.trView(t))
}

func (a *Agent) trRPC(to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID string `json:"@id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		t, ok := a.trs[body.ID]
		if !ok || t.State != "STARTED" {
			writeJSON(w, 400, map[string]any{"code": "400", "reason": []string{"invalid state transition"}})
			return
		}
		t.State = to
		writeJSON(w, 200, map[string]any{"request": body, "response": map[string]any{"@id": t.ID}})
	}
}

// dataplane serves both /transfer-process/{tp} and /{dp}/info.
func (a *Agent) dataplane(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id, action := r.PathValue("id"), r.PathValue("action")
	for _, t := range a.trs {
		if t.DataplaneID == "" {
			continue
		}
		if id == "transfer-process" && action == t.ID {
			writeJSON(w, 200, map[string]any{"id": t.DataplaneID, "state": "Started",
				"ingressConfig": map[string]any{"HttpListener": map[string]any{"token": t.Token}}})
			return
		}
		if id == t.DataplaneID && action == "info" {
			writeJSON(w, 200, map[string]any{"id": t.DataplaneID, "interaction_mode": "Pull",
				"ingress_url": "http://" + r.Host + "/dataplane/proxy/" + t.DataplaneID})
			return
		}
	}
	writeJSON(w, 404, map[string]any{"message": "Missing Resource Error"})
}

// proxy is the mock data service: deterministic records, filterable by region, gated by the pull token.
func (a *Agent) proxy(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	var t *transfer
	for _, x := range a.trs {
		if x.DataplaneID == r.PathValue("dp") {
			t = x
		}
	}
	a.mu.Unlock()
	switch {
	case t == nil:
		w.WriteHeader(http.StatusNotFound)
		return
	case r.Header.Get("Authorization") != "Bearer "+t.Token:
		w.WriteHeader(http.StatusUnauthorized)
		return
	case t.State == "TERMINATED" || t.State == "COMPLETED":
		w.WriteHeader(http.StatusGone)
		return
	case t.State != "STARTED":
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.PathValue("path") {
	case "missing":
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such resource"})
		return
	case "large":
	}
	rows := a.opts.Rows
	if r.PathValue("path") == "large" {
		rows = 5000
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n < rows {
		rows = n
	}
	regions := []string{"EU", "US", "ASIA"}
	region := r.URL.Query().Get("region")
	out := make([]map[string]any, 0, rows)
	for i := 1; len(out) < rows && i <= rows*3; i++ {
		rg := regions[i%3]
		if region != "" && !strings.EqualFold(region, rg) {
			continue
		}
		out = append(out, map[string]any{"id": i, "station": fmt.Sprintf("ST-%03d", i), "region": rg,
			"temperature_c": 10 + float64(i%25)/2, "measured_at": fmt.Sprintf("2024-01-%02dT12:00:00Z", 1+i%28)})
	}
	writeJSON(w, 200, map[string]any{"records": out, "count": len(out)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func datasetOfOffer(offerID string) string {
	return "urn:dataset:" + strings.TrimSuffix(strings.TrimPrefix(offerID, "urn:odrl-policy:"), "-offer")
}

func offer(dataset string) map[string]any {
	return map[string]any{"@id": "urn:odrl-policy:" + strings.TrimPrefix(dataset, "urn:dataset:") + "-offer", "@type": "Offer",
		"permission": []any{map[string]any{"action": "use"}}}
}

func dist(id, format string) map[string]any {
	return map[string]any{"@id": "urn:distribution:" + id, "format": format, "title": id,
		"accessService": map[string]any{"@id": "urn:data-service:mock", "endpointURL": "http://provider.fake:1200/dsp/current"}}
}

func catalog() map[string]any {
	ds := func(id, title, desc string, kw []string, dists ...map[string]any) map[string]any {
		return map[string]any{"@id": id, "@type": "Dataset", "title": map[string]any{"@language": "en", "@value": title},
			"description": desc, "keyword": kw, "hasPolicy": []any{offer(id)}, "distribution": dists}
	}
	weather := ds(DatasetWeather, "Weather Data 2024", "Hourly measurements from weather stations", []string{"climate", "weather"},
		dist("weather-pull", "http+pull"), dist("weather-push", "http+push"))
	weather["hasPolicy"] = append(weather["hasPolicy"].([]any), map[string]any{"@id": "urn:odrl-policy:weather-eu-only", "@type": "Offer",
		"permission": []any{map[string]any{"action": "use", "constraint": []any{map[string]any{"leftOperand": "spatial", "operator": "eq", "rightOperand": "EU"}}}}})
	return map[string]any{
		"@id": "urn:catalog:fake", "@type": "Catalog", "title": "Fake provider catalog",
		"service": []any{map[string]any{"@id": "urn:data-service:dsp", "endpointURL": "http://provider.fake:1200/dsp/current"}},
		"dataset": []any{
			weather,
			ds(DatasetTraffic, "Traffic Sensor Logs", "Loop detector counts per road segment", []string{"mobility"}, dist("traffic-pull", "http+pull")),
			ds(DatasetTransport, "Public Transport Schedules", "GTFS-like schedules", []string{"mobility", "transport"},
				dist("transport-json", "http+pull"), dist("transport-csv", "http+pull"), dist("transport-push", "http+push")),
			ds(DatasetRestrict, "Restricted Health Records", "The provider rejects every request", []string{"health"}, dist("restricted-pull", "http+pull")),
			ds(DatasetCounter, "Energy Consumption", "The provider answers with its own offer", []string{"energy"}, dist("energy-pull", "http+pull")),
		},
	}
}
