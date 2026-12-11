// Package core holds the domain types and the use cases behind the closed tool list.
// It depends on no transport, SQL or telemetry library.
package core

import (
	"encoding/json"
	"time"
)

// Peer is a provider the consumer can talk to over DSP.
type Peer struct {
	Alias       string `json:"alias,omitempty"`
	DID         string `json:"did"`
	URL         string `json:"url,omitempty"`
	DSPAddress  string `json:"dsp_address,omitempty"`
	Description string `json:"description,omitempty"`
}

type Participant struct {
	ID   string `json:"id"`
	Nick string `json:"nick,omitempty"`
	URL  string `json:"url,omitempty"`
	Type string `json:"type,omitempty"`
	Me   bool   `json:"me,omitempty"`
}

type Catalog struct {
	ID         string
	Title      string
	DSPAddress string // endpointURL of the provider's DSP service, if advertised
	Datasets   []Dataset
}

type Dataset struct {
	ID            string         `json:"id"`
	Title         string         `json:"title,omitempty"`
	Description   string         `json:"description,omitempty"`
	Keywords      []string       `json:"keywords,omitempty"`
	Themes        []string       `json:"themes,omitempty"`
	Issued        string         `json:"issued,omitempty"`
	Modified      string         `json:"modified,omitempty"`
	Creator       string         `json:"creator,omitempty"`
	Offers        []Offer        `json:"offers,omitempty"`
	Distributions []Distribution `json:"distributions,omitempty"`
	// Visualization is how the provider (or this server's config) suggests showing the data.
	Visualization *Visualization `json:"visualization,omitempty"`
}

type Offer struct {
	ID          string          `json:"offer_id"`
	Target      string          `json:"target,omitempty"`
	Actions     []string        `json:"actions,omitempty"`
	Constraints string          `json:"constraints_summary,omitempty"`
	Permission  json.RawMessage `json:"-"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

type Distribution struct {
	ID            string         `json:"id,omitempty"`
	Title         string         `json:"title,omitempty"`
	Format        string         `json:"format,omitempty"`
	Pull          bool           `json:"pull"`
	AccessService DataService    `json:"access_service,omitzero"`
	Visualization *Visualization `json:"visualization,omitempty"`
}

type DataService struct {
	ID                  string `json:"id,omitempty"`
	Title               string `json:"title,omitempty"`
	EndpointURL         string `json:"endpoint_url,omitempty"`
	EndpointDescription string `json:"endpoint_description,omitempty"`
}

// Negotiation states as the ds-agent reports them (DSP 2025-1 §8).
const (
	NegRequested  = "REQUESTED"
	NegOffered    = "OFFERED"
	NegAccepted   = "ACCEPTED"
	NegAgreed     = "AGREED"
	NegVerified   = "VERIFIED"
	NegFinalized  = "FINALIZED"
	NegTerminated = "TERMINATED"
)

type Negotiation struct {
	ID          string
	State       string
	Role        string
	PeerID      string
	ConsumerPID string
	ProviderPID string
	Error       string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Agreement struct {
	ID            string    `json:"agreement_id"`
	DatasetID     string    `json:"dataset_id"`
	ProviderDID   string    `json:"provider_did"`
	State         string    `json:"state"`
	NegotiationID string    `json:"negotiation_id"`
	CreatedAt     time.Time `json:"created_at"`
}

// Transfer states (DSP 2025-1 §10).
const (
	TrRequested  = "REQUESTED"
	TrStarted    = "STARTED"
	TrSuspended  = "SUSPENDED"
	TrCompleted  = "COMPLETED"
	TrTerminated = "TERMINATED"
)

type Transfer struct {
	ID          string
	State       string
	AgreementID string
	PeerID      string
	Format      string
	Error       string
}

// DataplaneAccess carries the consumer-side proxy address and the pull token, which never leaves the process.
type DataplaneAccess struct {
	DataplaneID     string
	State           string
	InteractionMode string
	IngressURL      string
	Token           Secret
}

type DataRequest struct {
	Path   string
	Params map[string]string
}

type DataResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

type PageReq struct {
	Limit  int
	Cursor string
}

type Page[T any] struct {
	Items      []T
	Total      int
	NextCursor string
}

type AgreementFilter struct {
	DatasetID   string
	ProviderDID string
}

// Connector states (flow F6).
const (
	StateUnknown      = "UNKNOWN"
	StateUp           = "UP"
	StateDegraded     = "DEGRADED"
	StateUnauthorized = "UNAUTHORIZED"
	StateDown         = "DOWN"
)

type ProbeResult struct {
	At          time.Time
	HealthOK    bool
	AuthOK      *bool
	Latency     time.Duration
	Circuits    []Circuit
	DSPVersions []string
	Participant *Participant
	Err         string
	AuthErr     string
}

type Circuit struct {
	Host  string `json:"host"`
	State string `json:"state"`
}

type ConnectorStatus struct {
	State               string       `json:"state"`
	BaseURL             string       `json:"base_url"`
	AuthMode            string       `json:"auth_mode"`
	Participant         *Participant `json:"participant,omitempty"`
	DSPVersions         []string     `json:"dsp_versions,omitempty"`
	Circuits            []Circuit    `json:"circuits,omitempty"`
	TokenExpiresInS     *int64       `json:"token_expires_in_s,omitempty"`
	LastProbeAt         *time.Time   `json:"last_probe_at,omitempty"`
	LastOKAt            *time.Time   `json:"last_ok_at,omitempty"`
	LatencyMS           int64        `json:"latency_ms"`
	ConsecutiveFailures int          `json:"consecutive_failures"`
	LastError           string       `json:"last_error,omitempty"`
}

type StateTransition struct {
	At     time.Time `json:"at"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Cause  string    `json:"cause"`
	Detail string    `json:"detail,omitempty"`
}

// Operation is a negotiation or transfer started through this server, kept for reuse and audit.
type Operation struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	ProviderDID  string     `json:"provider_did"`
	DatasetID    string     `json:"dataset_id,omitempty"`
	OfferID      string     `json:"offer_id,omitempty"`
	AgreementID  string     `json:"agreement_id,omitempty"`
	DataplaneID  string     `json:"dataplane_id,omitempty"`
	State        string     `json:"state"`
	StateReason  string     `json:"state_reason,omitempty"`
	Initiator    string     `json:"initiator"`
	InvocationID string     `json:"invocation_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
}

const (
	OpNegotiation = "negotiation"
	OpTransfer    = "transfer"
)

type OperationQuery struct {
	Kind        string
	ProviderDID string
	DatasetID   string
	OfferID     string
	AgreementID string
	States      []string
}

type OperationFilter struct {
	Kind  string
	State string
	Limit int
}

// Invocation is one tool call as stored for audit.
type Invocation struct {
	ID             string     `json:"id"`
	SessionID      string     `json:"session_id"`
	ClientName     string     `json:"client_name,omitempty"`
	ClientVersion  string     `json:"client_version,omitempty"`
	Transport      string     `json:"transport"`
	Tool           string     `json:"tool"`
	ArgsJSON       string     `json:"args,omitempty"`
	ArgsHash       string     `json:"args_hash"`
	Status         string     `json:"status"`
	ErrorCode      string     `json:"error_code,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	ResultSummary  string     `json:"result_summary,omitempty"`
	ResultBytes    int        `json:"result_bytes"`
	Truncated      bool       `json:"truncated"`
	UpstreamCount  int        `json:"upstream_count"`
	ConnectorState string     `json:"connector_state,omitempty"`
	TraceID        string     `json:"trace_id,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	DurationMS     int64      `json:"duration_ms"`
}

type UpstreamCall struct {
	InvocationID string        `json:"invocation_id,omitempty"`
	Method       string        `json:"method"`
	Route        string        `json:"route"`
	StatusCode   int           `json:"status_code"`
	Attempt      int           `json:"attempt"`
	Duration     time.Duration `json:"-"`
	DurationMS   int64         `json:"duration_ms"`
	Error        string        `json:"error,omitempty"`
	At           time.Time     `json:"at"`
}

type InvocationFilter struct {
	Tool      string
	Status    string
	SessionID string
	Since     time.Time
	Limit     int
}
