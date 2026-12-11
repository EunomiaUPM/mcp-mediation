package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func intp(i int) *int { return &i }

func TestWaitUntilStopsAtStableOrBudget(t *testing.T) {
	c := newClock()
	n := 0
	v, ok, err := WaitUntil(ctx, c, time.Minute, Backoff{Initial: time.Second, Max: 4 * time.Second},
		func(context.Context) (int, error) { n++; return n, nil }, func(v int) bool { return v == 3 })
	if err != nil || !ok || v != 3 {
		t.Fatalf("got %d %v %v", v, ok, err)
	}
	_, ok, _ = WaitUntil(ctx, c, 5*time.Second, Backoff{Initial: time.Second, Max: 2 * time.Second},
		func(context.Context) (int, error) { return 0, nil }, func(int) bool { return false })
	if ok {
		t.Fatal("expected budget exhaustion")
	}
}

func TestPeersResolveAliasDIDAndDefault(t *testing.T) {
	f := newFixture()
	p, err := f.peers.Resolve(ctx, "")
	if err != nil || p.DID != "did:web:provider" || p.DSPAddress != "http://provider/dsp/current" {
		t.Fatalf("default peer: %+v %v", p, err)
	}
	if _, err := f.peers.Resolve(ctx, "PROVIDER-A"); err != nil {
		t.Fatal("alias lookup must be case-insensitive")
	}
	if _, err := f.peers.Resolve(ctx, "nope"); !IsCode(err, CodeProviderUnknown) {
		t.Fatalf("want provider_unknown, got %v", err)
	}
	f.conn.participant = []Participant{{ID: "did:web:other", URL: "http://other:1300/api/v1/gate/access"}}
	p, err = f.peers.Resolve(ctx, "did:web:other")
	if err != nil || p.DSPAddress != "http://other:1300/dsp/current" {
		t.Fatalf("mate peer: %+v %v", p, err)
	}
}

func TestListDatasetsFiltersAndPaginates(t *testing.T) {
	f := newFixture()
	out, err := f.disc.ListDatasets(ctx, ListDatasetsInput{Query: "meteorologicas"})
	if err != nil || out.Total != 1 || out.Datasets[0].ID != "urn:dataset:1" {
		t.Fatalf("accent-insensitive search failed: %+v %v", out, err)
	}
	out, _ = f.disc.ListDatasets(ctx, ListDatasetsInput{Limit: 2})
	if out.Total != 3 || len(out.Datasets) != 2 || out.NextOffset == nil || *out.NextOffset != 2 {
		t.Fatalf("pagination: %+v", out)
	}
	out, _ = f.disc.ListDatasets(ctx, ListDatasetsInput{Keyword: "CLIMATE"})
	if out.Total != 1 {
		t.Fatalf("keyword filter: %+v", out)
	}
}

func TestNegotiateVerifiesAndReturnsAgreement(t *testing.T) {
	f := newFixture(NegRequested, NegAgreed, NegAgreed, NegVerified, NegFinalized)
	out, err := f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1"})
	if err != nil || out.Status != "agreed" || out.AgreementID != "urn:agreement:1" {
		t.Fatalf("%+v %v", out, err)
	}
	if f.conn.verified != 1 {
		t.Fatalf("verification sent %d times", f.conn.verified)
	}
	if len(f.conn.tags) != 1 || f.conn.tags[0]["eunomia:agent"] != "mcp" {
		t.Fatalf("initiator tag missing: %v", f.conn.tags)
	}
	// Idempotent: a second call reuses the stored agreement without a new request.
	out, err = f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1"})
	if err != nil || !out.Reused || f.conn.requests != 1 {
		t.Fatalf("reuse failed: %+v requests=%d", out, f.conn.requests)
	}
}

func TestNegotiatePendingWhenProviderIsSlow(t *testing.T) {
	f := newFixture(NegRequested)
	out, err := f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1", WaitSeconds: intp(5)})
	if err != nil || out.Status != "pending" || out.Reason == "" {
		t.Fatalf("%+v %v", out, err)
	}
	// The open negotiation is resumed, not duplicated.
	f.conn.negStates = []string{NegFinalized}
	f.conn.negCalls = 0
	out, err = f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1"})
	if err != nil || out.Status != "agreed" || f.conn.requests != 1 {
		t.Fatalf("resume: %+v %v requests=%d", out, err, f.conn.requests)
	}
}

func TestNegotiateAcceptsProviderOfferAndReportsTermination(t *testing.T) {
	f := newFixture(NegOffered, NegAccepted, NegFinalized)
	if out, err := f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1"}); err != nil || out.Status != "agreed" || f.conn.accepted != 1 {
		t.Fatalf("offer acceptance: %+v %v", out, err)
	}
	f = newFixture(NegRequested, NegTerminated)
	if _, err := f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1"}); !IsCode(err, CodePolicyRejected) {
		t.Fatalf("want policy_rejected, got %v", err)
	}
	if _, err := f.neg.NegotiateAccess(ctx, NegotiateInput{DatasetID: "urn:dataset:1", OfferID: "urn:odrl-policy:9"}); !IsCode(err, CodeNotFound) {
		t.Fatalf("unknown offer must be not_found, got %v", err)
	}
}

func TestQueryRunsWholeCycleAndHidesToken(t *testing.T) {
	f := newFixture(NegRequested, NegFinalized)
	ctx, rec := WithInvocation(ctx, "inv-1")
	out, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:1", Params: map[string]string{"region": "EU"}})
	if err != nil || out.Status != "ok" || out.RowCount == nil || *out.RowCount != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	if out.TransferID == "" || out.AgreementID == "" || len(rec.Steps()) < 4 {
		t.Fatalf("missing orchestration info: %+v steps=%v", out, rec.Steps())
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "s3cr3t-token") {
		t.Fatal("dataplane token leaked into the tool output")
	}
	// Second query reuses the STARTED transfer.
	if _, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:1"}); err != nil || f.conn.transfers != 1 {
		t.Fatalf("transfer not reused: %v transfers=%d", err, f.conn.transfers)
	}
}

func TestQueryDistributionChoice(t *testing.T) {
	f := newFixture()
	out, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:2"})
	if err != nil || out.Status != "choose_distribution" || len(out.Distributions) != 2 || f.conn.requests != 0 {
		t.Fatalf("several pull distributions must ask first: %+v %v", out, err)
	}
	out, err = f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:2", DistributionID: "urn:distribution:b"})
	if err != nil || out.Status != "ok" {
		t.Fatalf("explicit distribution: %+v %v", out, err)
	}
	if _, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:3"}); !IsCode(err, CodeNotFound) {
		t.Fatalf("push-only dataset must be not_found, got %v", err)
	}
	if _, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:1", DistributionID: "urn:distribution:push"}); !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("push distribution must be rejected, got %v", err)
	}
}

func TestQueryWithoutAutoContract(t *testing.T) {
	f := newFixture()
	f.acc.cfg.AutoContract = false
	if _, err := f.acc.QueryDataService(ctx, QueryInput{DatasetID: "urn:dataset:1"}); !IsCode(err, CodeNeedsDecision) {
		t.Fatalf("want needs_decision, got %v", err)
	}
}

func TestValidateDataRequest(t *testing.T) {
	bad := []string{"../etc", "a/../b", "http://evil", "//evil", "a?x=1", "a\nb", `a\b`}
	for _, p := range bad {
		if ValidateDataRequest(p, nil) == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if err := ValidateDataRequest("records/2024", map[string]string{"region": "EU", "start_date": "2024-01-01"}); err != nil {
		t.Fatal(err)
	}
	if ValidateDataRequest("", map[string]string{"bad key": "x"}) == nil {
		t.Error("param key with space accepted")
	}
}

func TestT_RF_23_StatusMachine(t *testing.T) {
	conn := &fakeConn{}
	st := newMem()
	m := NewStatusMonitor(conn, st, newClock(), quietLog(), StatusConfig{FailuresToDown: 3, DegradedLatency: time.Second})
	yes, no := true, false
	steps := []struct {
		probe ProbeResult
		want  string
	}{
		{ProbeResult{HealthOK: true, AuthOK: &yes}, StateUp},
		{ProbeResult{HealthOK: false, Err: "refused"}, StateDegraded},
		{ProbeResult{HealthOK: false}, StateDegraded},
		{ProbeResult{HealthOK: false}, StateDown},
		{ProbeResult{HealthOK: true, AuthOK: &no}, StateUnauthorized},
		{ProbeResult{HealthOK: true, AuthOK: &yes, Latency: 3 * time.Second}, StateDegraded},
		{ProbeResult{HealthOK: true, AuthOK: &yes, Circuits: []Circuit{{Host: "h", State: "open"}}}, StateDegraded},
		{ProbeResult{HealthOK: true, AuthOK: &yes}, StateUp},
	}
	for i, s := range steps {
		conn.probe = s.probe
		if got := m.ProbeNow(ctx, "probe").State; got != s.want {
			t.Fatalf("step %d: got %s want %s", i, got, s.want)
		}
	}
	if len(st.trans) != 6 {
		t.Fatalf("expected 6 transitions, got %d", len(st.trans))
	}
	m.ReportFailure(ctx, Errf(CodeConnectorUnauthorized, "401"))
	if m.Gate() == nil || !IsCode(m.Gate(), CodeConnectorUnauthorized) {
		t.Fatal("gate must reject while UNAUTHORIZED")
	}
}

func TestT_RNF_07_SecretNeverPrints(t *testing.T) {
	s := NewSecret("abc")
	b, _ := json.Marshal(struct{ T Secret }{s})
	if strings.Contains(string(b), "abc") || strings.Contains(s.String(), "abc") {
		t.Fatal("secret leaked")
	}
}

func TestLocalSourceListsOwnCatalog(t *testing.T) {
	f := newFixture()
	out, err := f.disc.ListDatasets(ctx, ListDatasetsInput{Source: "local"})
	if err != nil || out.Total != 3 || out.Source != "local" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestErrorsWrapAndClassify(t *testing.T) {
	base := Errf(CodeNotFound, "missing %s", "x").WithHint("look elsewhere")
	wrapped := fmt.Errorf("outer: %w", base)
	if !IsCode(wrapped, CodeNotFound) || AsError(wrapped).Hint != "look elsewhere" {
		t.Fatal("wrapped core error lost")
	}
	plain := AsError(errors.New("boom"))
	if plain.Code != CodeUpstream || !strings.Contains(plain.Error(), "boom") {
		t.Fatalf("plain error: %+v", plain)
	}
	cause := errors.New("root")
	e := &Error{Code: CodeUpstream, Message: "m", Cause: cause}
	if !errors.Is(e, cause) {
		t.Fatal("Unwrap broken")
	}
}

func TestSecretRedactedInLogsAndFormatting(t *testing.T) {
	s := NewSecret("abc")
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "token", s)
	if strings.Contains(buf.String(), "abc") || strings.Contains(fmt.Sprintf("%#v %v", s, s), "abc") || s.Reveal() != "abc" {
		t.Fatal("secret leaked")
	}
}

func TestContextErrorsBecomeTimeouts(t *testing.T) {
	if AsError(context.DeadlineExceeded).Code != CodeTimeout || !AsError(context.Canceled).Retryable || AsError(nil) != nil {
		t.Fatal("context errors not normalised")
	}
}
