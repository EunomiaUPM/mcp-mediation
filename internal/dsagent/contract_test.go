package dsagent

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// specPaths lists ds-agent's OpenAPI documents; merged_openapi.json lacks the transfer RPCs that
// fe-gateway.yaml declares, so both are read. Override the folder with DSAGENT_OPENAPI_DIR.
func specPaths() []string {
	dir := os.Getenv("DSAGENT_OPENAPI_DIR")
	if dir == "" {
		dir = "../../../ds-protocol/static/specs/openapi"
	}
	return []string{filepath.Join(dir, "merged_openapi.json"), filepath.Join(dir, "fe-gateway.yaml")}
}

type specRoute struct {
	re      *regexp.Regexp
	tmpl    string
	methods map[string]bool
}

func loadSpec(t *testing.T) []specRoute {
	var out []specRoute
	param := regexp.MustCompile(`\\\{[^}]+\\\}`)
	for _, file := range specPaths() {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Skipf("OpenAPI spec not available: %v", err)
		}
		var doc struct {
			Paths map[string]map[string]any `json:"paths" yaml:"paths"`
		}
		if strings.HasSuffix(file, ".json") {
			err = json.Unmarshal(b, &doc)
		} else {
			err = yaml.Unmarshal(b, &doc)
		}
		if err != nil {
			t.Fatal(err)
		}
		for p, ops := range doc.Paths {
			r := specRoute{tmpl: p, methods: map[string]bool{}, re: regexp.MustCompile("^" + param.ReplaceAllString(regexp.QuoteMeta(p), `[^/]+`) + "$")}
			for m := range ops {
				r.methods[strings.ToUpper(m)] = true
			}
			out = append(out, r)
		}
	}
	return out
}

// TestClientRoutesExistInOpenAPI calls every adapter method and checks each request against the spec.
func TestT_RNF_01_ClientRoutesExistInOpenAPI(t *testing.T) {
	spec := loadSpec(t)
	var mu sync.Mutex
	seen := map[string]bool{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Method+" "+r.URL.EscapedPath()] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/info"):
			w.Write([]byte(`{"ingress_url":"http://` + r.Host + `/dataplane/proxy/urn:dp:1"}`)) //nolint:errcheck
		case strings.HasSuffix(r.URL.Path, "/did.json"):
			w.Write([]byte(`{"id":"did:web:x"}`)) //nolint:errcheck
		case strings.Contains(r.URL.Path, "/agreements/process/"):
			w.Write([]byte(`{"items":[{"id":"urn:agreement:1"}]}`)) //nolint:errcheck
		case strings.Contains(r.URL.Path, "/rpc/") || strings.Contains(r.URL.Path, "bff-rpc"):
			w.Write([]byte(`{"request":{},"response":{"@id":"urn:x:1"},"negotiationAgentModel":{"id":"urn:negotiation-process:1"},"transferAgentModel":{"id":"urn:transfer-process:1"}}`)) //nolint:errcheck
		case strings.Contains(r.URL.Path, "transfer-process/"):
			w.Write([]byte(`{"id":"urn:dp:1","ingressConfig":{"HttpListener":{"token":"t"}}}`)) //nolint:errcheck
		case r.URL.Path == "/health":
			w.Write([]byte(`"OK"`)) //nolint:errcheck
		default:
			w.Write([]byte(`{"id":"urn:x:1","items":[],"@graph":[]}`)) //nolint:errcheck
		}
	})
	c, srv := newTestClient(t, h, nil)
	peer := core.Peer{DID: "did:web:p", URL: srv.URL, DSPAddress: srv.URL + "/dsp/current"}
	offer := core.Offer{ID: "urn:odrl-policy:1", Raw: json.RawMessage(`{"@id":"urn:odrl-policy:1"}`)}
	page := core.PageReq{Limit: 5}
	c.Probe(ctx)
	_, _ = c.PeerCatalog(ctx, peer, false)
	_, _ = c.PeerDataset(ctx, peer, "urn:dataset:1")
	_, _ = c.LocalDatasets(ctx, page)
	_, _ = c.LocalDataset(ctx, "urn:dataset:1")
	_, _ = c.KnownParticipants(ctx)
	_, _ = c.ResolveDID(ctx, srv.URL)
	_, _ = c.RequestContract(ctx, peer, offer)
	_, _ = c.GetNegotiation(ctx, "urn:negotiation-process:1")
	_ = c.VerifyAgreement(ctx, "urn:negotiation-process:1")
	_ = c.AcceptOffer(ctx, "urn:negotiation-process:1")
	_ = c.TagNegotiation(ctx, "urn:negotiation-process:1", map[string]any{"eunomia:agent": "mcp"})
	_, _ = c.AgreementForNegotiation(ctx, "urn:negotiation-process:1")
	_, _ = c.GetAgreement(ctx, "urn:agreement:1")
	_, _ = c.ListAgreements(ctx, core.AgreementFilter{}, page)
	_, _ = c.NegotiationHistory(ctx, "urn:negotiation-process:1")
	_, _ = c.RequestTransfer(ctx, peer, "urn:agreement:1", "http+pull")
	_, _ = c.GetTransfer(ctx, "urn:transfer-process:1")
	_ = c.TagTransfer(ctx, "urn:transfer-process:1", map[string]any{"eunomia:agent": "mcp"})
	_ = c.CompleteTransfer(ctx, "urn:transfer-process:1")
	_ = c.TerminateTransfer(ctx, "urn:transfer-process:1", "test")
	acc, _ := c.DataplaneAccess(ctx, "urn:transfer-process:1")
	_, _ = c.FetchData(ctx, acc, core.DataRequest{Path: "records"})
	c.UseBFF(true)
	_, _ = c.RequestTransfer(ctx, peer, "urn:agreement:1", "http+pull")

	var missing []string
	for call := range seen {
		method, path, _ := strings.Cut(call, " ")
		ok := false
		for _, r := range spec {
			if r.re.MatchString(path) && r.methods[method] {
				ok = true
				break
			}
		}
		if !ok {
			missing = append(missing, call)
		}
	}
	sort.Strings(missing)
	if len(seen) < 20 {
		t.Fatalf("only %d distinct calls recorded", len(seen))
	}
	if len(missing) > 0 {
		t.Fatalf("routes not in ds-agent OpenAPI:\n  %s", strings.Join(missing, "\n  "))
	}
	t.Logf("%d distinct calls, all in the spec", len(seen))
}
