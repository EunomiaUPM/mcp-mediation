package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

func openTest(t *testing.T) *SQL {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "t.db") + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	s, err := Open(context.Background(), "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestT_RF_35_SQLiteInvocationLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	inv := core.Invocation{ID: "01A", SessionID: "s1", Transport: "stdio", Tool: "list_datasets", ArgsHash: "h", Status: "running", StartedAt: now}
	if err := s.RecordInvocation(ctx, inv); err != nil {
		t.Fatal(err)
	}
	fin := now.Add(time.Second)
	inv.Status, inv.FinishedAt, inv.DurationMS, inv.ResultSummary = "ok", &fin, 1000, "3 datasets"
	if err := s.RecordInvocation(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUpstreamCalls(ctx, []core.UpstreamCall{{InvocationID: "01A", Method: "POST", Route: "/r", StatusCode: 200, Attempt: 1, At: now}}); err != nil {
		t.Fatal(err)
	}
	got, calls, err := s.GetInvocation(ctx, "01A")
	if err != nil || got.Status != "ok" || got.FinishedAt == nil || !got.StartedAt.Equal(now) || len(calls) != 1 {
		t.Fatalf("%+v %v %v", got, calls, err)
	}
	list, _ := s.ListInvocations(ctx, core.InvocationFilter{Tool: "list_datasets", Since: now.Add(-time.Minute)})
	if len(list) != 1 {
		t.Fatalf("list: %d", len(list))
	}
	n, err := s.Purge(ctx, now.Add(time.Hour), now.Add(time.Hour))
	if err != nil || n < 2 {
		t.Fatalf("purge removed %d (%v)", n, err)
	}
}

func TestOperationsFindByStateAndUpsert(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	now := time.Now()
	op := core.Operation{ID: "urn:negotiation-process:1", Kind: core.OpNegotiation, ProviderDID: "did:x", DatasetID: "urn:dataset:1",
		State: core.NegRequested, Initiator: "mcp", CreatedAt: now, UpdatedAt: now}
	if err := s.UpsertOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	op.State, op.AgreementID = core.NegFinalized, "urn:agreement:1"
	if err := s.UpsertOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	found, err := s.FindOperation(ctx, core.OperationQuery{Kind: core.OpNegotiation, ProviderDID: "did:x", DatasetID: "urn:dataset:1",
		States: []string{core.NegFinalized}})
	if err != nil || found == nil || found.AgreementID != "urn:agreement:1" {
		t.Fatalf("%+v %v", found, err)
	}
	none, _ := s.FindOperation(ctx, core.OperationQuery{Kind: core.OpTransfer})
	if none != nil {
		t.Fatal("unexpected transfer")
	}
}

func TestT_RF_33_ProbesAndTransitions(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	ok := true
	if err := s.RecordProbe(ctx, core.ProbeResult{At: time.Now(), HealthOK: true, AuthOK: &ok}, core.StateUp); err != nil {
		t.Fatal(err)
	}
	_ = s.RecordTransition(ctx, core.StateTransition{At: time.Now(), From: "UNKNOWN", To: "UP", Cause: "startup"})
	tr, err := s.RecentTransitions(ctx, 5)
	if err != nil || len(tr) != 1 || tr[0].To != "UP" {
		t.Fatalf("%+v %v", tr, err)
	}
}
