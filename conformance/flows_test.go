package conformance

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eunomia-upm/mcp-dsagent/internal/fakeagent"
)

// TestT_RF_12_DiscoveryIsPagedAndFiltered: list_datasets pages with limit/offset and filters by text and keyword.
func TestT_RF_12_DiscoveryIsPagedAndFiltered(t *testing.T) {
	e := newEnv(t)
	r := e.mustOK("list_datasets", map[string]any{"provider": "provider-a", "limit": 2})
	if len(r.list("datasets")) != 2 || r.body["total"].(float64) != 5 || r.body["next_offset"].(float64) != 2 {
		t.Fatalf("page 1: %v", r.body)
	}
	r = e.mustOK("list_datasets", map[string]any{"provider": "provider-a", "limit": 2, "offset": 4})
	if len(r.list("datasets")) != 1 || r.body["next_offset"] != nil {
		t.Fatalf("last page: %v", r.body)
	}
	r = e.mustOK("list_datasets", map[string]any{"provider": "provider-a", "keyword": "mobility"})
	if r.body["total"].(float64) != 2 {
		t.Fatalf("keyword: %v", r.body)
	}
	r = e.mustOK("list_datasets", map[string]any{"provider": "provider-a", "query": "WEATHER stations"})
	if r.body["total"].(float64) != 1 {
		t.Fatalf("query: %v", r.body)
	}
}

// TestT_RF_13_ProvidersByAliasOrDID: providers resolve by alias, DID or default; authorities are not providers.
func TestT_RF_13_ProvidersByAliasOrDID(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"provider-a", fakeagent.ProviderDID, ""} {
		if r := e.call("list_datasets", map[string]any{"provider": p}); r.isErr {
			t.Errorf("provider %q: %v", p, r.body)
		}
	}
	if r := e.call("list_datasets", map[string]any{"provider": "nobody"}); r.code() != "provider_unknown" {
		t.Fatalf("unknown alias: %v", r.body)
	}
	r := e.mustOK("list_providers", nil)
	for _, p := range r.list("providers") {
		if strings.Contains(p.(map[string]any)["did"].(string), "authority") {
			t.Fatal("authority listed as provider")
		}
	}
}

// TestT_RF_14_NegotiateDrivesToAgreementAndTagsInitiator: negotiate_access verifies, returns the agreement and tags eunomia:agent.
func TestT_RF_14_NegotiateDrivesToAgreementAndTagsInitiator(t *testing.T) {
	e := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.AgreeAfter = 3 }))
	r := e.mustOK("negotiate_access", map[string]any{"provider": "provider-a", "dataset_id": fakeagent.DatasetWeather})
	if r.str("status") != "agreed" || r.str("agreement_id") == "" {
		t.Fatalf("%v", r.body)
	}
	state, props := e.agent.Negotiation(r.str("negotiation_id"))
	if state != "FINALIZED" || props["eunomia:agent"] != "mcp" {
		t.Fatalf("state %s props %v", state, props)
	}
	again := e.mustOK("negotiate_access", map[string]any{"provider": "provider-a", "dataset_id": fakeagent.DatasetWeather})
	if again.body["reused"] != true || again.str("agreement_id") != r.str("agreement_id") {
		t.Fatalf("not idempotent: %v", again.body)
	}
}

// TestT_RF_14_SlowProviderReturnsPending: if the provider has not decided within wait_seconds the tool says pending.
func TestT_RF_14_SlowProviderReturnsPending(t *testing.T) {
	e := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.AgreeAfter = 1 << 20 }))
	r := e.mustOK("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "wait_seconds": 1})
	if r.str("status") != "pending" || r.str("negotiation_id") == "" {
		t.Fatalf("%v", r.body)
	}
	g := e.mustOK("get_negotiation", map[string]any{"negotiation_id": r.str("negotiation_id")})
	if g.str("state") != "REQUESTED" {
		t.Fatalf("get_negotiation: %v", g.body)
	}
}

// TestT_RF_14_ProviderOfferIsAcceptedAndRejectionReported: offers are accepted; a termination is policy_rejected.
func TestT_RF_14_ProviderOfferIsAcceptedAndRejectionReported(t *testing.T) {
	e := newEnv(t)
	if r := e.mustOK("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetCounter}); r.str("status") != "agreed" {
		t.Fatalf("offer: %v", r.body)
	}
	if r := e.call("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetRestrict}); r.code() != "policy_rejected" {
		t.Fatalf("termination: %v", r.body)
	}
}

// TestT_RF_15_StartTransferReachesStarted: start_transfer requests http+pull with autoStart and waits for STARTED.
func TestT_RF_15_StartTransferReachesStarted(t *testing.T) {
	e := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.StartAfter = 3 }))
	n := e.mustOK("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	tr := e.mustOK("start_transfer", map[string]any{"agreement_id": n.str("agreement_id")})
	if tr.str("state") != "STARTED" || tr.str("transfer_id") == "" {
		t.Fatalf("%v", tr.body)
	}
	g := e.mustOK("get_transfer", map[string]any{"transfer_id": tr.str("transfer_id")})
	if dp, _ := g.body["dataplane"].(map[string]any); dp["ready"] != true {
		t.Fatalf("dataplane not ready: %v", g.body)
	}
}

// TestT_RF_16_QueryReadsThroughDataplaneWithoutExposingToken: data comes via the proxy; the pull token never reaches the LLM.
func TestT_RF_16_QueryReadsThroughDataplaneWithoutExposingToken(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "params": map[string]any{"region": "EU"}})
	if q.str("status") != "ok" || q.body["row_count"] == nil {
		t.Fatalf("%v", q.body)
	}
	b, _ := json.Marshal(q.body)
	if strings.Contains(string(b), "pull-token") {
		t.Fatal("pull token exposed")
	}
	for _, rec := range q.body["data"].(map[string]any)["records"].([]any) {
		if rec.(map[string]any)["region"] != "EU" {
			t.Fatal("params not forwarded")
		}
	}
	for _, tool := range []string{"get_transfer", "stop_transfer"} {
		r := e.mustOK(tool, map[string]any{"transfer_id": q.str("transfer_id")})
		if b, _ := json.Marshal(r.body); strings.Contains(string(b), "pull-token") {
			t.Fatalf("%s exposes the token", tool)
		}
	}
}

// TestT_RF_17_WithoutAutoContractQueryAsksFirst: with orchestration.auto_contract off, query needs an explicit decision.
func TestT_RF_17_WithoutAutoContractQueryAsksFirst(t *testing.T) {
	e := newEnv(t, with("orchestration.auto_contract", false))
	if r := e.call("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic}); r.code() != "needs_decision" {
		t.Fatalf("%v", r.body)
	}
}

// TestT_RF_18_QueryChainsContractAndTransfer: query_data_service with only a dataset negotiates, transfers and reads.
func TestT_RF_18_QueryChainsContractAndTransfer(t *testing.T) {
	e := newEnv(t, agentOpts(func(o *fakeagent.Options) { o.AgreeAfter = 2; o.StartAfter = 2 }))
	q := e.mustOK("query_data_service", map[string]any{"provider": "provider-a", "dataset_id": fakeagent.DatasetWeather})
	if q.str("status") != "ok" || q.str("agreement_id") == "" || q.str("transfer_id") == "" || len(q.list("steps")) < 4 {
		t.Fatalf("%v", q.body)
	}
	before := e.agent.Calls()
	q2 := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetWeather})
	if q2.str("transfer_id") != q.str("transfer_id") {
		t.Fatal("started transfer not reused")
	}
	if e.agent.Calls()-before > 4 {
		t.Fatalf("reuse made %d upstream calls", e.agent.Calls()-before)
	}
}

// TestT_RF_18_SeveralPullDistributionsAskWhichOne: with several pull distributions the tool lists them and starts nothing.
func TestT_RF_18_SeveralPullDistributionsAskWhichOne(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTransport})
	if q.str("status") != "choose_distribution" || len(q.list("distributions")) != 2 {
		t.Fatalf("%v", q.body)
	}
	if ag := e.mustOK("list_agreements", nil); len(ag.list("agreements")) != 0 {
		t.Fatal("a contract was started before choosing")
	}
	q = e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTransport, "distribution_id": "urn:distribution:transport-csv"})
	if q.str("status") != "ok" {
		t.Fatalf("%v", q.body)
	}
	if r := e.call("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetWeather, "distribution_id": "urn:distribution:weather-push"}); r.code() != "invalid_argument" {
		t.Fatalf("push distribution: %v", r.body)
	}
}

// TestT_RF_16_StoppedTransferIsNotReadable: after stop_transfer the data can no longer be read with that transfer.
func TestT_RF_16_StoppedTransferIsNotReadable(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	e.mustOK("stop_transfer", map[string]any{"transfer_id": q.str("transfer_id"), "mode": "terminate", "reason": "done"})
	r := e.call("query_data_service", map[string]any{"transfer_id": q.str("transfer_id")})
	if !r.isErr {
		t.Fatalf("read after stop: %v", r.body)
	}
}

// TestT_RF_16_DataServiceErrorsAreReported: a non-2xx answer of the provider's service is not reported as ok.
func TestT_RF_16_DataServiceErrorsAreReported(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "path": "missing"})
	if q.str("status") != "data_service_error" || q.body["http_status"].(float64) != 404 || q.str("reason") == "" {
		t.Fatalf("%v", q.body)
	}
}

// TestT_RNF_02_NoPolicyDecisionsInTheMCP: the server only sequences consumer calls; it never decides for the provider
// nor writes catalog or policy data.
func TestT_RNF_02_NoPolicyDecisionsInTheMCP(t *testing.T) {
	e := newEnv(t)
	e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetWeather})
	e.call("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetRestrict})
	e.mustOK("negotiate_access", map[string]any{"dataset_id": fakeagent.DatasetCounter})
	for _, p := range e.agent.Requests() {
		method, path, _ := strings.Cut(p, " ")
		for _, banned := range []string{"setup-agreement", "setup-offer", "setup-finalization", "negotiations/rpc/setup-termination"} {
			if strings.Contains(path, banned) {
				t.Errorf("provider-side decision called: %s", p)
			}
		}
		if strings.HasPrefix(path, "/api/v1/catalog-agent") && method != "GET" {
			t.Errorf("catalog written: %s", p)
		}
	}
}

// TestT_RNF_08_EncodedTraversalIsRejected: percent-encoded ".." cannot reach the data service.
func TestT_RNF_08_EncodedTraversalIsRejected(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"%2e%2e/%2e%2e/etc/passwd", "a/%252e%252e/b", "%2F%2Fevil"} {
		if r := e.call("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "path": p}); r.code() != "invalid_argument" {
			t.Errorf("%q: %v", p, r.body)
		}
	}
}

// TestT_RF_16_MaxRowsKeepsAnswersSmall: max_rows trims the row list and row_count keeps the total.
func TestT_RF_16_MaxRowsKeepsAnswersSmall(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic, "max_rows": 3})
	if q.body["rows_returned"].(float64) != 3 || q.body["row_count"].(float64) != 50 {
		t.Fatalf("%v", q.body)
	}
	if n := len(q.body["data"].(map[string]any)["records"].([]any)); n != 3 {
		t.Fatalf("%d rows returned", n)
	}
}

// TestT_RF_16_StopIsIdempotentAndClosedTransferFallsBack: stopping twice is a no-op; a closed transfer with
// dataset_id gets a fresh transfer instead of an error.
func TestT_RF_16_StopIsIdempotentAndClosedTransferFallsBack(t *testing.T) {
	e := newEnv(t)
	q := e.mustOK("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetTraffic})
	id := q.str("transfer_id")
	e.mustOK("stop_transfer", map[string]any{"transfer_id": id})
	if r := e.mustOK("stop_transfer", map[string]any{"transfer_id": id}); r.str("state") != "COMPLETED" {
		t.Fatalf("second stop: %v", r.body)
	}
	r := e.call("query_data_service", map[string]any{"transfer_id": id})
	if r.code() != "transfer_suspended" || r.body["error"].(map[string]any)["retryable"] != false {
		t.Fatalf("closed transfer: %v", r.body)
	}
	q2 := e.mustOK("query_data_service", map[string]any{"transfer_id": id, "dataset_id": fakeagent.DatasetTraffic})
	if q2.str("status") != "ok" || q2.str("transfer_id") == id {
		t.Fatalf("fallback: %v", q2.body)
	}
}

// TestT_RF_14_FailuresKeepProgress: when the provider rejects, the error carries the ids already obtained.
func TestT_RF_14_FailuresKeepProgress(t *testing.T) {
	e := newEnv(t)
	r := e.call("query_data_service", map[string]any{"dataset_id": fakeagent.DatasetRestrict})
	d, _ := r.body["error"].(map[string]any)["details"].(map[string]any)
	if r.code() != "policy_rejected" || d["negotiation_id"] == nil || d["steps"] == nil {
		t.Fatalf("%v", r.body)
	}
}

// TestT_RF_12_ListShowsReadableDistributions: list_datasets says how many distributions query_data_service can read.
func TestT_RF_12_ListShowsReadableDistributions(t *testing.T) {
	e := newEnv(t)
	r := e.mustOK("list_datasets", nil)
	want := map[string]float64{fakeagent.DatasetTransport: 2, fakeagent.DatasetWeather: 1}
	for _, d := range r.list("datasets") {
		m := d.(map[string]any)
		if w, ok := want[m["id"].(string)]; ok && m["readable_distributions"].(float64) != w {
			t.Errorf("%s: %v", m["id"], m["readable_distributions"])
		}
	}
}
