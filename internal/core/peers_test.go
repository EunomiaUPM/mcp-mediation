package core

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

const providerDID = "did:web:provider"

func newTestPeers(cfg []Peer, mates []Participant) *Peers {
	return NewPeers(&fakeConn{participant: mates}, slog.New(slog.NewTextHandler(io.Discard, nil)), cfg)
}

// An onboarded peer is reached at the address the connector registered, not at the one derived from its URL.
func TestResolvePrefersConnectorAddressOfOnboardedPeer(t *testing.T) {
	p := newTestPeers([]Peer{{Alias: "a", DID: providerDID, URL: "http://127.0.0.1:1200"}},
		[]Participant{{ID: providerDID, URL: "http://provider:1200/api/v1/gate/access"}})
	for _, ref := range []string{"a", providerDID, ""} {
		got, err := p.Resolve(context.Background(), ref)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", ref, err)
		}
		if got.DSPAddress != "http://provider:1200/dsp/current" {
			t.Fatalf("Resolve(%q) address = %s", ref, got.DSPAddress)
		}
	}
	list, err := p.List(context.Background(), "")
	if err != nil || len(list) != 1 || list[0].DSPAddress != "http://provider:1200/dsp/current" {
		t.Fatalf("List = %+v, %v", list, err)
	}
}

// An explicit dsp_address in config always wins over the connector's record.
func TestResolveKeepsExplicitDSPAddress(t *testing.T) {
	p := newTestPeers([]Peer{{Alias: "a", DID: providerDID, URL: "http://127.0.0.1:1200", DSPAddress: "http://edge/dsp"}},
		[]Participant{{ID: providerDID, URL: "http://provider:1200/api/v1/gate/access"}})
	got, err := p.Resolve(context.Background(), "a")
	if err != nil || got.DSPAddress != "http://edge/dsp" {
		t.Fatalf("Resolve = %+v, %v", got, err)
	}
}

// A peer the connector has not onboarded keeps the address derived from its URL.
func TestResolveFallsBackToConfiguredURL(t *testing.T) {
	p := newTestPeers([]Peer{{Alias: "a", DID: providerDID, URL: "http://127.0.0.1:1200"}}, nil)
	got, err := p.Resolve(context.Background(), "a")
	if err != nil || got.DSPAddress != "http://127.0.0.1:1200/dsp/current" {
		t.Fatalf("Resolve = %+v, %v", got, err)
	}
}
