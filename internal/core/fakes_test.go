package core

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"
)

// fakeClock advances instantly whenever someone waits on it.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- t
	return ch
}

// fakeConn is a scripted ds-agent.
type fakeConn struct {
	mu          sync.Mutex
	probe       ProbeResult
	catalog     Catalog
	negStates   []string // states returned by successive GetNegotiation calls; the last one sticks
	negCalls    int
	trStates    []string
	trCalls     int
	verified    int
	accepted    int
	requests    int
	transfers   int
	tags        []map[string]any
	data        DataResponse
	dataErr     error
	participant []Participant
}

func (f *fakeConn) Probe(context.Context) ProbeResult { return f.probe }
func (f *fakeConn) PeerCatalog(context.Context, Peer, bool) (Catalog, error) {
	return f.catalog, nil
}
func (f *fakeConn) PeerDataset(_ context.Context, _ Peer, id string) (Dataset, error) {
	for _, d := range f.catalog.Datasets {
		if d.ID == id {
			return d, nil
		}
	}
	return Dataset{}, Errf(CodeNotFound, "no dataset %s", id)
}
func (f *fakeConn) LocalDatasets(context.Context, PageReq) (Page[Dataset], error) {
	return Page[Dataset]{Items: f.catalog.Datasets}, nil
}
func (f *fakeConn) LocalDataset(ctx context.Context, id string) (Dataset, error) {
	return f.PeerDataset(ctx, Peer{}, id)
}
func (f *fakeConn) KnownParticipants(context.Context) ([]Participant, error) {
	return f.participant, nil
}
func (f *fakeConn) ResolveDID(context.Context, string) (string, error) {
	return "did:web:provider", nil
}
func (f *fakeConn) RequestContract(context.Context, Peer, Offer) (Negotiation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	return Negotiation{ID: "urn:negotiation-process:1", State: NegRequested}, nil
}
func (f *fakeConn) GetNegotiation(_ context.Context, id string) (Negotiation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.negCalls, len(f.negStates)-1)
	f.negCalls++
	return Negotiation{ID: id, State: f.negStates[i]}, nil
}
func (f *fakeConn) VerifyAgreement(context.Context, string) error {
	f.mu.Lock()
	f.verified++
	f.mu.Unlock()
	return nil
}
func (f *fakeConn) AcceptOffer(context.Context, string) error {
	f.mu.Lock()
	f.accepted++
	f.mu.Unlock()
	return nil
}
func (f *fakeConn) TagNegotiation(_ context.Context, _ string, p map[string]any) error {
	f.tags = append(f.tags, p)
	return nil
}
func (f *fakeConn) AgreementForNegotiation(context.Context, string) (Agreement, error) {
	return Agreement{ID: "urn:agreement:1", DatasetID: "urn:dataset:1", ProviderDID: "did:web:provider"}, nil
}
func (f *fakeConn) GetAgreement(context.Context, string) (Agreement, error) {
	return Agreement{ID: "urn:agreement:1", DatasetID: "urn:dataset:1", ProviderDID: "did:web:provider"}, nil
}
func (f *fakeConn) ListAgreements(context.Context, AgreementFilter, PageReq) (Page[Agreement], error) {
	return Page[Agreement]{Items: []Agreement{{ID: "urn:agreement:1", DatasetID: "urn:dataset:1", ProviderDID: "did:web:provider"},
		{ID: "urn:agreement:2", DatasetID: "urn:dataset:2", ProviderDID: "did:web:other"}}, Total: 2}, nil
}
func (f *fakeConn) NegotiationHistory(context.Context, string) ([]HistoryEntry, error) {
	return nil, nil
}
func (f *fakeConn) RequestTransfer(context.Context, Peer, string, string) (Transfer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transfers++
	return Transfer{ID: "urn:transfer-process:1", State: TrRequested}, nil
}
func (f *fakeConn) GetTransfer(_ context.Context, id string) (Transfer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.trStates) == 0 {
		return Transfer{ID: id, State: TrStarted}, nil
	}
	i := min(f.trCalls, len(f.trStates)-1)
	f.trCalls++
	return Transfer{ID: id, State: f.trStates[i]}, nil
}
func (f *fakeConn) TagTransfer(context.Context, string, map[string]any) error { return nil }
func (f *fakeConn) CompleteTransfer(context.Context, string) error            { return nil }
func (f *fakeConn) TerminateTransfer(context.Context, string, string) error   { return nil }
func (f *fakeConn) DataplaneAccess(context.Context, string) (DataplaneAccess, error) {
	return DataplaneAccess{DataplaneID: "urn:dataplane:1", IngressURL: "http://x/dataplane/proxy/1", Token: NewSecret("s3cr3t-token")}, nil
}
func (f *fakeConn) FetchData(context.Context, DataplaneAccess, DataRequest) (DataResponse, error) {
	return f.data, f.dataErr
}

// memStore is an in-memory Store.
type memStore struct {
	mu    sync.Mutex
	ops   map[string]Operation
	trans []StateTransition
}

func newMem() *memStore { return &memStore{ops: map[string]Operation{}} }

func (m *memStore) RecordInvocation(context.Context, Invocation) error        { return nil }
func (m *memStore) RecordUpstreamCalls(context.Context, []UpstreamCall) error { return nil }
func (m *memStore) ListInvocations(context.Context, InvocationFilter) ([]Invocation, error) {
	return nil, nil
}
func (m *memStore) GetInvocation(context.Context, string) (*Invocation, []UpstreamCall, error) {
	return nil, nil, nil
}
func (m *memStore) UpsertOperation(_ context.Context, op Operation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops[op.ID] = op
	return nil
}
func (m *memStore) FindOperation(_ context.Context, q OperationQuery) (*Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, op := range m.ops {
		if op.Kind != q.Kind || (q.ProviderDID != "" && op.ProviderDID != q.ProviderDID) ||
			(q.DatasetID != "" && op.DatasetID != q.DatasetID) || (q.OfferID != "" && op.OfferID != q.OfferID) ||
			(q.AgreementID != "" && op.AgreementID != q.AgreementID) {
			continue
		}
		if len(q.States) > 0 {
			ok := false
			for _, s := range q.States {
				ok = ok || s == op.State
			}
			if !ok {
				continue
			}
		}
		o := op
		return &o, nil
	}
	return nil, nil
}
func (m *memStore) GetOperation(_ context.Context, id string) (*Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if op, ok := m.ops[id]; ok {
		return &op, nil
	}
	return nil, nil
}
func (m *memStore) ListOperations(context.Context, OperationFilter) ([]Operation, error) {
	return nil, nil
}
func (m *memStore) RecordProbe(context.Context, ProbeResult, string) error { return nil }
func (m *memStore) RecordTransition(_ context.Context, t StateTransition) error {
	m.trans = append(m.trans, t)
	return nil
}
func (m *memStore) RecentTransitions(context.Context, int) ([]StateTransition, error) {
	return m.trans, nil
}
func (m *memStore) Purge(context.Context, time.Time, time.Time) (int64, error) { return 0, nil }
func (m *memStore) Ping(context.Context) error                                 { return nil }
func (m *memStore) Close() error                                               { return nil }

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testCatalog() Catalog {
	return Catalog{Datasets: []Dataset{
		{ID: "urn:dataset:1", Title: "Weather Data 2024", Description: "Estaciones meteorológicas", Keywords: []string{"climate"},
			Offers: []Offer{{ID: "urn:odrl-policy:1", Actions: []string{"use"}}},
			Distributions: []Distribution{{ID: "urn:distribution:pull", Format: "http+pull", Pull: true},
				{ID: "urn:distribution:push", Format: "http+push"}}},
		{ID: "urn:dataset:2", Title: "Traffic", Offers: []Offer{{ID: "urn:odrl-policy:2"}},
			Distributions: []Distribution{{ID: "urn:distribution:a", Format: "http+pull", Pull: true},
				{ID: "urn:distribution:b", Format: "http+pull", Pull: true}}},
		{ID: "urn:dataset:3", Title: "Push only", Offers: []Offer{{ID: "urn:odrl-policy:3"}},
			Distributions: []Distribution{{ID: "urn:distribution:c", Format: "http+push"}}},
	}}
}

type fixture struct {
	conn  *fakeConn
	store *memStore
	clock *fakeClock
	peers *Peers
	neg   *Contracting
	acc   *Access
	disc  *Discovery
}

func newFixture(negStates ...string) *fixture {
	f := &fixture{conn: &fakeConn{catalog: testCatalog(), negStates: negStates, data: DataResponse{Status: 200,
		ContentType: "application/json", Body: []byte(`{"records":[{"a":1},{"a":2}]}`)}},
		store: newMem(), clock: newClock()}
	if len(f.conn.negStates) == 0 {
		f.conn.negStates = []string{NegFinalized}
	}
	log := quietLog()
	f.peers = NewPeers(f.conn, log, []Peer{{Alias: "provider-a", URL: "http://provider"}})
	poll := Backoff{Initial: 100 * time.Millisecond, Max: time.Second}
	f.neg = NewContracting(f.conn, f.peers, f.store, f.clock, log, ContractingConfig{AutoVerify: true, AcceptOffers: true,
		MaxWait: 2 * time.Minute, Poll: poll})
	f.acc = NewAccess(f.conn, f.peers, f.store, f.clock, log, f.neg, AccessConfig{MaxWait: time.Minute, Poll: poll,
		AutoContract: true, OrchMaxWait: 90 * time.Second, MaxDataBytes: 1 << 20})
	f.disc = NewDiscovery(f.conn, f.peers, f.store, f.clock, DiscoveryConfig{CacheTTL: time.Minute})
	return f
}
