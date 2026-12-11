package core

import (
	"context"
	"encoding/json"
	"time"
)

// Connector is everything the core needs from the consumer ds-agent.
type Connector interface {
	Probe(ctx context.Context) ProbeResult

	PeerCatalog(ctx context.Context, peer Peer, noCache bool) (Catalog, error)
	PeerDataset(ctx context.Context, peer Peer, datasetID string) (Dataset, error)
	LocalDatasets(ctx context.Context, page PageReq) (Page[Dataset], error)
	LocalDataset(ctx context.Context, datasetID string) (Dataset, error)
	KnownParticipants(ctx context.Context) ([]Participant, error)
	ResolveDID(ctx context.Context, baseURL string) (string, error)

	RequestContract(ctx context.Context, peer Peer, offer Offer) (Negotiation, error)
	GetNegotiation(ctx context.Context, id string) (Negotiation, error)
	VerifyAgreement(ctx context.Context, negotiationID string) error
	AcceptOffer(ctx context.Context, negotiationID string) error
	TagNegotiation(ctx context.Context, negotiationID string, props map[string]any) error
	AgreementForNegotiation(ctx context.Context, negotiationID string) (Agreement, error)
	GetAgreement(ctx context.Context, id string) (Agreement, error)
	ListAgreements(ctx context.Context, f AgreementFilter, page PageReq) (Page[Agreement], error)
	NegotiationHistory(ctx context.Context, negotiationID string) ([]HistoryEntry, error)

	RequestTransfer(ctx context.Context, peer Peer, agreementID, format string) (Transfer, error)
	GetTransfer(ctx context.Context, id string) (Transfer, error)
	TagTransfer(ctx context.Context, transferID string, props map[string]any) error
	CompleteTransfer(ctx context.Context, id string) error
	TerminateTransfer(ctx context.Context, id, reason string) error
	DataplaneAccess(ctx context.Context, transferID string) (DataplaneAccess, error)
	FetchData(ctx context.Context, acc DataplaneAccess, req DataRequest) (DataResponse, error)
}

type HistoryEntry struct {
	Type string    `json:"type"`
	At   time.Time `json:"at"`
}

// Store persists invocations, operations and connector state.
type Store interface {
	RecordInvocation(ctx context.Context, inv Invocation) error
	RecordUpstreamCalls(ctx context.Context, calls []UpstreamCall) error
	ListInvocations(ctx context.Context, f InvocationFilter) ([]Invocation, error)
	GetInvocation(ctx context.Context, id string) (*Invocation, []UpstreamCall, error)

	UpsertOperation(ctx context.Context, op Operation) error
	FindOperation(ctx context.Context, q OperationQuery) (*Operation, error)
	GetOperation(ctx context.Context, id string) (*Operation, error)
	ListOperations(ctx context.Context, f OperationFilter) ([]Operation, error)

	RecordProbe(ctx context.Context, p ProbeResult, state string) error
	RecordTransition(ctx context.Context, t StateTransition) error
	RecentTransitions(ctx context.Context, limit int) ([]StateTransition, error)

	Purge(ctx context.Context, invocationsBefore, stateBefore time.Time) (int64, error)
	Ping(ctx context.Context) error
	Close() error
}

// Clock is injected so that polling and probing are testable.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type SystemClock struct{}

func (SystemClock) Now() time.Time                         { return time.Now() }
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Secret hides its value from logs, JSON and fmt.
type Secret struct{ v string }

func NewSecret(v string) Secret               { return Secret{v: v} }
func (s Secret) Reveal() string               { return s.v }
func (s Secret) Empty() bool                  { return s.v == "" }
func (s Secret) String() string               { return "[redacted]" }
func (s Secret) GoString() string             { return "[redacted]" }
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal("[redacted]") }
func (s Secret) LogValue() string             { return "[redacted]" }
