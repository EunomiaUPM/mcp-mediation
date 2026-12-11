package dsagent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

var ctx = context.Background()

type countingTokens struct {
	n           atomic.Int32
	invalidated atomic.Int32
}

func (c *countingTokens) Token(context.Context) (string, error) {
	return "tok-" + string(rune('0'+c.n.Add(1))), nil
}
func (c *countingTokens) Invalidate() { c.invalidated.Add(1) }

func newTestClient(t *testing.T, h http.Handler, tokens TokenSource) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Options{BaseURL: srv.URL, AuthHeader: "Authorization", AuthScheme: "Bearer", Tokens: tokens,
		ConnectTimeout: time.Second, RequestTimeout: 5 * time.Second, DataplaneTimeout: 5 * time.Second,
		MaxAttempts: 3, InitialBackoff: time.Millisecond, BreakerFailures: 50, BreakerWindow: time.Minute,
		BreakerOpenFor: time.Second, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return c, srv
}

func TestParseRealCatalog(t *testing.T) {
	b, err := os.ReadFile("testdata/catalog_rpc.json")
	if err != nil {
		t.Skip("fixture missing")
	}
	var res rpcResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	cat := parseCatalog(res.Response)
	if len(cat.Datasets) != 3 || !strings.HasSuffix(cat.DSPAddress, "/dsp/current") {
		t.Fatalf("catalog: %d datasets, dsp %q", len(cat.Datasets), cat.DSPAddress)
	}
	for _, d := range cat.Datasets {
		if d.Title == "" || len(d.Offers) == 0 || len(d.Distributions) == 0 {
			t.Errorf("dataset %s incomplete: %+v", d.ID, d)
		}
		for _, o := range d.Offers {
			if o.ID == "" || len(o.Actions) == 0 || len(o.Permission) == 0 {
				t.Errorf("offer incomplete: %+v", o)
			}
		}
	}
}

func TestRequestsCarryAuthTraceAndRouteTemplates(t *testing.T) {
	var gotAuth, gotPath string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.EscapedPath()
		w.Write([]byte(`{"id":"urn:negotiation-process:1","state":"FINALIZED","correlation":{"peerParticipantId":"did:x"}}`)) //nolint:errcheck
	})
	c, _ := newTestClient(t, h, &countingTokens{})
	ictx, rec := core.WithInvocation(ctx, "inv")
	n, err := c.GetNegotiation(ictx, "urn:negotiation-process:1")
	if err != nil || n.State != core.NegFinalized || n.PeerID != "did:x" {
		t.Fatalf("%+v %v", n, err)
	}
	if gotAuth != "Bearer tok-1" || !strings.HasSuffix(gotPath, "/negotiation-processes/urn:negotiation-process:1") {
		t.Fatalf("auth %q path %q", gotAuth, gotPath)
	}
	calls := rec.Calls()
	if len(calls) != 1 || calls[0].Route != "/api/v1/negotiation-agent/negotiation-processes/{id}" || calls[0].InvocationID != "inv" {
		t.Fatalf("recorded calls: %+v", calls)
	}
}

func TestT_RNF_10_ReauthOn401AndRetryOn503(t *testing.T) {
	var hits atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch hits.Add(1) {
		case 1:
			w.WriteHeader(http.StatusUnauthorized)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Write([]byte(`{"id":"urn:transfer-process:1","state":"STARTED","correlation":{"agreementId":"urn:agreement:1"}}`)) //nolint:errcheck
		}
	})
	tokens := &countingTokens{}
	c, _ := newTestClient(t, h, tokens)
	tr, err := c.GetTransfer(ctx, "urn:transfer-process:1")
	if err != nil || tr.AgreementID != "urn:agreement:1" || tokens.invalidated.Load() != 1 || hits.Load() != 3 {
		t.Fatalf("%+v %v invalidated=%d hits=%d", tr, err, tokens.invalidated.Load(), hits.Load())
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		route  func(c *Client) error
		want   string
	}{
		{404, `{"message":"Missing Resource Error","error_code":3200}`, func(c *Client) error { _, e := c.GetAgreement(ctx, "urn:agreement:x"); return e }, core.CodeNotFound},
		{403, `{"message":"Forbidden"}`, func(c *Client) error { _, e := c.GetAgreement(ctx, "urn:agreement:x"); return e }, core.CodeConnectorUnauthorized},
		{502, `{"message":"Provider Error","details":"no GNAP token for peer"}`, func(c *Client) error {
			_, e := c.PeerCatalog(ctx, core.Peer{DID: "did:x"}, false)
			return e
		}, core.CodeProviderNotOnboarded},
		{400, `{"code":"400","reason":["bad offer"]}`, func(c *Client) error {
			_, e := c.RequestContract(ctx, core.Peer{DID: "did:x"}, core.Offer{ID: "urn:odrl-policy:1"})
			return e
		}, core.CodeInvalidArgument},
	}
	for _, tc := range cases {
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body)) //nolint:errcheck
		})
		c, _ := newTestClient(t, h, nil)
		if err := tc.route(c); !core.IsCode(err, tc.want) {
			t.Errorf("status %d: want %s got %v", tc.status, tc.want, err)
		}
	}
}

func TestT_RNF_10_UnreachableIsConnectorUnavailable(t *testing.T) {
	c, srv := newTestClient(t, http.NotFoundHandler(), nil)
	srv.Close()
	if _, err := c.GetTransfer(ctx, "urn:transfer-process:1"); !core.IsCode(err, core.CodeConnectorUnavailable) {
		t.Fatalf("want connector_unavailable, got %v", err)
	}
}

func TestT_RNF_08_DataplaneFetchUsesTokenAndGuardsHost(t *testing.T) {
	var gotAuth, gotURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/transfer-agent/dataplane/dataplane-processes/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "transfer-process" {
			w.Write([]byte(`{"id":"urn:dataplane:1","state":"Started","ingressConfig":{"HttpListener":{"token":"pull-secret"}}}`)) //nolint:errcheck
			return
		}
		w.Write([]byte(`{"ingress_url":"http://` + r.Host + `/dataplane/proxy/urn:dataplane:1","interaction_mode":"Pull"}`)) //nolint:errcheck
	})
	mux.HandleFunc("/dataplane/proxy/", func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotURL = r.Header.Get("Authorization"), r.URL.String()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[1,2,3]`)) //nolint:errcheck
	})
	c, _ := newTestClient(t, mux, &countingTokens{})
	acc, err := c.DataplaneAccess(ctx, "urn:transfer-process:1")
	if err != nil || acc.Token.Reveal() != "pull-secret" {
		t.Fatalf("%v", err)
	}
	resp, err := c.FetchData(ctx, acc, core.DataRequest{Path: "records", Params: map[string]string{"region": "EU"}})
	if err != nil || string(resp.Body) != "[1,2,3]" {
		t.Fatalf("%v", err)
	}
	if gotAuth != "Bearer pull-secret" || !strings.Contains(gotURL, "/records?region=EU") {
		t.Fatalf("auth %q url %q", gotAuth, gotURL)
	}
	acc.IngressURL = "http://169.254.169.254/latest/meta-data"
	if _, err := c.FetchData(ctx, acc, core.DataRequest{}); err == nil || strings.Contains(err.Error(), "pull-secret") {
		t.Fatalf("foreign ingress host must be refused without leaking the token: %v", err)
	}
	gotAuth, gotURL = "", ""
	acc.IngressURL = "http://consumer:1100/dataplane/proxy/urn:dataplane:1"
	if _, err := c.FetchData(ctx, acc, core.DataRequest{}); err != nil || gotAuth != "Bearer pull-secret" {
		t.Fatalf("the connector's own proxy under an internal host must be read at the base URL: %v", err)
	}
}

func TestDataplaneStatusMapping(t *testing.T) {
	for status, want := range map[int]string{401: core.CodeTransferNotReady, 403: core.CodeTransferSuspended} {
		c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }), nil)
		acc := core.DataplaneAccess{IngressURL: srv.URL + "/dataplane/proxy/x", Token: core.NewSecret("t")}
		if _, err := c.FetchData(ctx, acc, core.DataRequest{}); !core.IsCode(err, want) {
			t.Errorf("%d: want %s got %v", status, want, err)
		}
	}
}
