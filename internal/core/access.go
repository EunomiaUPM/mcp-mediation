package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type AccessConfig struct {
	Format       string
	MaxWait      time.Duration
	Poll         Backoff
	AutoContract bool
	OrchMaxWait  time.Duration
	Initiator    string
	MaxDataBytes int
	Viz          *Visualizations
}

// Access implements start_transfer, get_transfer, query_data_service and stop_transfer.
type Access struct {
	conn  Connector
	peers *Peers
	store Store
	clock Clock
	log   *slog.Logger
	neg   *Contracting
	cfg   AccessConfig

	mu     sync.Mutex
	tokens map[string]DataplaneAccess // transfer id -> dataplane access, kept in memory only
}

func NewAccess(conn Connector, peers *Peers, store Store, clock Clock, log *slog.Logger, neg *Contracting, cfg AccessConfig) *Access {
	if cfg.Format == "" {
		cfg.Format = "http+pull"
	}
	if cfg.Initiator == "" {
		cfg.Initiator = "mcp"
	}
	return &Access{conn: conn, peers: peers, store: store, clock: clock, log: log, neg: neg, cfg: cfg,
		tokens: map[string]DataplaneAccess{}}
}

type StartTransferInput struct {
	AgreementID string `json:"agreement_id" jsonschema:"agreement URN from negotiate_access or list_agreements"`
	Provider    string `json:"provider,omitempty" jsonschema:"provider alias or DID; read from the agreement when omitted"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for STARTED, 0-60, default 20"`
}

type StartTransferOutput struct {
	TransferID  string `json:"transfer_id"`
	State       string `json:"state"`
	Ready       bool   `json:"ready"`
	Status      string `json:"status"` // started | pending | terminated
	AgreementID string `json:"agreement_id"`
	Reused      bool   `json:"reused,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

func (a *Access) budget(ws *int, def time.Duration) time.Duration {
	if ws == nil {
		return def
	}
	return min(time.Duration(*ws)*time.Second, a.cfg.MaxWait)
}

func (a *Access) StartTransfer(ctx context.Context, in StartTransferInput) (StartTransferOutput, error) {
	ag, err := a.conn.GetAgreement(ctx, in.AgreementID)
	if err != nil {
		return StartTransferOutput{}, err
	}
	var peer Peer
	if in.Provider != "" {
		peer, err = a.peers.Resolve(ctx, in.Provider)
	} else {
		peer, err = a.peers.Resolve(ctx, ag.ProviderDID)
	}
	if err != nil {
		return StartTransferOutput{}, err
	}
	return a.startTransfer(ctx, peer, ag, a.cfg.Format, a.budget(in.WaitSeconds, 20*time.Second))
}

func (a *Access) startTransfer(ctx context.Context, peer Peer, ag Agreement, format string, budget time.Duration) (StartTransferOutput, error) {
	if op, _ := a.store.FindOperation(ctx, OperationQuery{Kind: OpTransfer, AgreementID: ag.ID,
		States: []string{TrStarted, TrRequested}}); op != nil {
		if tr, err := a.conn.GetTransfer(ctx, op.ID); err == nil && (tr.State == TrStarted || tr.State == TrRequested) {
			out, err := a.waitTransfer(ctx, *op, budget)
			out.Reused = true
			return out, err
		}
	}
	Step(ctx, "requesting "+format+" transfer with autoStart")
	tr, err := a.conn.RequestTransfer(ctx, peer, ag.ID, format)
	if err != nil {
		return StartTransferOutput{}, err
	}
	if err := a.conn.TagTransfer(ctx, tr.ID, initiatorProps(a.cfg.Initiator)); err != nil {
		a.log.Debug("tagging transfer failed", "transfer", tr.ID, "error", err)
	}
	now := a.clock.Now()
	op := Operation{ID: tr.ID, Kind: OpTransfer, ProviderDID: peer.DID, DatasetID: ag.DatasetID, AgreementID: ag.ID,
		State: firstNonEmpty(tr.State, TrRequested), Initiator: a.cfg.Initiator, InvocationID: InvocationID(ctx),
		CreatedAt: now, UpdatedAt: now}
	_ = a.store.UpsertOperation(ctx, op)
	return a.waitTransfer(ctx, op, budget)
}

func (a *Access) waitTransfer(ctx context.Context, op Operation, budget time.Duration) (StartTransferOutput, error) {
	tr, _, err := WaitUntil(ctx, a.clock, budget, a.cfg.Poll,
		func(ctx context.Context) (Transfer, error) { return a.conn.GetTransfer(ctx, op.ID) },
		func(t Transfer) bool { return t.State != TrRequested })
	out := StartTransferOutput{TransferID: op.ID, AgreementID: op.AgreementID, State: op.State, Status: "pending"}
	if err != nil {
		return out, err
	}
	op.State, op.StateReason, op.UpdatedAt = tr.State, tr.Error, a.clock.Now()
	out.State = tr.State
	switch tr.State {
	case TrStarted:
		out.Status, out.Ready = "started", true
	case TrTerminated, TrCompleted:
		out.Status = "terminated"
		now := a.clock.Now()
		op.ClosedAt = &now
		out.Reason = tr.Error
	case TrSuspended:
		out.Reason = "the provider suspended the transfer"
	default:
		out.Reason = "the provider has not started the transfer yet; retry get_transfer later"
	}
	_ = a.store.UpsertOperation(ctx, op)
	if out.Status == "terminated" {
		return out, Errf(CodePolicyRejected, "the transfer ended in %s%s", tr.State, suffix(tr.Error))
	}
	return out, nil
}

type GetTransferInput struct {
	TransferID string `json:"transfer_id" jsonschema:"transfer process URN"`
}

type DataplaneView struct {
	ID              string `json:"id,omitempty"`
	State           string `json:"state,omitempty"`
	InteractionMode string `json:"interaction_mode,omitempty"`
	Ready           bool   `json:"ready"`
}

type GetTransferOutput struct {
	TransferID  string        `json:"transfer_id"`
	State       string        `json:"state"`
	AgreementID string        `json:"agreement_id,omitempty"`
	ProviderDID string        `json:"provider_did,omitempty"`
	Format      string        `json:"format,omitempty"`
	StateReason string        `json:"state_reason,omitempty"`
	Dataplane   DataplaneView `json:"dataplane"`
}

func (a *Access) GetTransfer(ctx context.Context, in GetTransferInput) (GetTransferOutput, error) {
	tr, err := a.conn.GetTransfer(ctx, in.TransferID)
	if err != nil {
		return GetTransferOutput{}, err
	}
	out := GetTransferOutput{TransferID: tr.ID, State: tr.State, AgreementID: tr.AgreementID, ProviderDID: tr.PeerID,
		Format: tr.Format, StateReason: tr.Error}
	if acc, err := a.conn.DataplaneAccess(ctx, tr.ID); err == nil {
		out.Dataplane = DataplaneView{ID: acc.DataplaneID, State: acc.State, InteractionMode: acc.InteractionMode,
			Ready: tr.State == TrStarted && !acc.Token.Empty()}
	}
	if op, _ := a.store.GetOperation(ctx, tr.ID); op != nil && op.State != tr.State {
		op.State, op.UpdatedAt = tr.State, a.clock.Now()
		_ = a.store.UpsertOperation(ctx, *op)
	}
	return out, nil
}

type QueryInput struct {
	TransferID     string            `json:"transfer_id,omitempty" jsonschema:"read through this STARTED transfer"`
	Provider       string            `json:"provider,omitempty" jsonschema:"provider alias or DID, with dataset_id"`
	DatasetID      string            `json:"dataset_id,omitempty" jsonschema:"dataset URN; contract and transfer are obtained automatically when missing"`
	DistributionID string            `json:"distribution_id,omitempty" jsonschema:"http+pull distribution to use when the dataset has several"`
	Path           string            `json:"path,omitempty" jsonschema:"relative path appended to the data service, e.g. records/2024"`
	Params         map[string]string `json:"params,omitempty" jsonschema:"query parameters forwarded to the data service, e.g. {\"region\":\"EU\"}"`
	WaitSeconds    *int              `json:"wait_seconds,omitempty" jsonschema:"total wait for contract and transfer, 0-120, default 90"`
	MaxRows        int               `json:"max_rows,omitempty" jsonschema:"return at most this many rows of a JSON list (row_count keeps the total), 1-1000"`
}

type DistributionChoice struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Format string `json:"format"`
	Pull   bool   `json:"pull"`
}

type QueryOutput struct {
	Status        string               `json:"status"` // ok | pending | choose_distribution | data_service_error
	TransferID    string               `json:"transfer_id,omitempty"`
	AgreementID   string               `json:"agreement_id,omitempty"`
	NegotiationID string               `json:"negotiation_id,omitempty"`
	HTTPStatus    int                  `json:"http_status,omitempty"`
	ContentType   string               `json:"content_type,omitempty"`
	RowCount      *int                 `json:"row_count,omitempty"`
	RowsReturned  *int                 `json:"rows_returned,omitempty"`
	Bytes         int                  `json:"bytes,omitempty"`
	Data          any                  `json:"data,omitempty"`
	Text          string               `json:"text,omitempty"`
	Distributions []DistributionChoice `json:"distributions,omitempty"`
	Steps         []string             `json:"steps,omitempty"`
	Reason        string               `json:"reason,omitempty"`
	// Visualization suggests how to show data (from the provider's catalog or this server's config).
	Visualization *Visualization `json:"visualization,omitempty"`
}

var (
	paramKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.\-\[\]]{1,64}$`)
	pathSegRe  = regexp.MustCompile(`^[A-Za-z0-9_.\-~%:@!$&'()*+,;=]*$`)
)

// ValidateDataRequest rejects paths and params that could escape the data service.
func ValidateDataRequest(path string, params map[string]string) error {
	if len(path) > 512 {
		return Errf(CodeInvalidArgument, "path is too long")
	}
	if strings.Contains(path, "://") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\r\n?#\\") {
		return Errf(CodeInvalidArgument, "path must be a relative path without scheme, query or fragment")
	}
	// Check the path as the data service will see it: percent-decoding must not reveal traversal.
	decoded := path
	for range 3 {
		d, err := url.PathUnescape(decoded)
		if err != nil {
			return Errf(CodeInvalidArgument, "path has an invalid percent-encoding")
		}
		if d == decoded {
			break
		}
		decoded = d
	}
	if strings.ContainsAny(decoded, "\r\n?#\\") || strings.Contains(decoded, "://") || strings.Contains(decoded, "//") ||
		strings.HasPrefix(decoded, "/") {
		return Errf(CodeInvalidArgument, "path must be a relative path without scheme, query or fragment")
	}
	for _, p := range []string{path, decoded} {
		for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
			if seg == ".." || seg == "." || (p == path && !pathSegRe.MatchString(seg)) {
				return Errf(CodeInvalidArgument, "path segment %q is not allowed", seg)
			}
		}
	}
	if len(params) > 32 {
		return Errf(CodeInvalidArgument, "too many params (max 32)")
	}
	for k, v := range params {
		if !paramKeyRe.MatchString(k) {
			return Errf(CodeInvalidArgument, "param name %q is not allowed", k)
		}
		if len(v) > 512 || strings.ContainsAny(v, "\r\n") {
			return Errf(CodeInvalidArgument, "param %q value is too long or has line breaks", k)
		}
	}
	return nil
}

// QueryDataService reads data, running negotiation and transfer first when needed (auto_contract).
// closedTransfer is the error for reading a transfer that is over; retrying it cannot succeed.
func closedTransfer(id, state string) error {
	e := Errf(CodeTransferSuspended, "transfer %s is %s", id, state).
		WithHint("call query_data_service with dataset_id to obtain a new transfer")
	e.Retryable = state == TrSuspended
	return e
}

func (a *Access) QueryDataService(ctx context.Context, in QueryInput) (QueryOutput, error) {
	in.Path = strings.TrimLeft(in.Path, "/")
	if err := ValidateDataRequest(in.Path, in.Params); err != nil {
		return QueryOutput{}, err
	}
	if in.MaxRows < 0 || in.MaxRows > 1000 {
		return QueryOutput{}, Errf(CodeInvalidArgument, "max_rows must be between 1 and 1000")
	}
	transferID := in.TransferID
	out := QueryOutput{Status: "ok"}
	if transferID != "" {
		tr, err := a.conn.GetTransfer(ctx, transferID)
		switch {
		case err != nil:
			return out, err
		case tr.State == TrStarted:
		case in.DatasetID != "":
			// The transfer is over; obtain a new one for the dataset instead of failing.
			Step(ctx, "transfer "+transferID+" is "+tr.State+"; using dataset_id instead")
			transferID = ""
		default:
			return out, closedTransfer(transferID, tr.State)
		}
	}
	if transferID == "" {
		if in.DatasetID == "" {
			return out, Errf(CodeInvalidArgument, "pass transfer_id, or dataset_id (and provider)")
		}
		res, done, err := a.ensureTransfer(ctx, in)
		if err != nil || !done {
			res.Steps = stepsOf(ctx)
			return res, withProgress(err, res)
		}
		out = res
		transferID = res.TransferID
	}
	out.TransferID = transferID
	if in.Path != "" || len(in.Params) > 0 {
		keys := make([]string, 0, len(in.Params))
		for k := range in.Params {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		Step(ctx, fmt.Sprintf("GET /%s params %v", in.Path, keys))
	}
	resp, err := a.fetch(ctx, transferID, DataRequest{Path: in.Path, Params: in.Params})
	if IsCode(err, CodeTransferSuspended) {
		// The proxy answers 403 both for a stopped transfer and for the provider's service refusing the request.
		if tr, gerr := a.conn.GetTransfer(ctx, transferID); gerr == nil && tr.State == TrStarted {
			err, resp = nil, DataResponse{Status: 403, ContentType: "text/plain", Body: []byte("forbidden by the provider's data service")}
		} else if gerr == nil {
			err = closedTransfer(transferID, tr.State)
		}
	}
	if err != nil {
		out.Steps = stepsOf(ctx)
		return out, withProgress(err, out)
	}
	out.HTTPStatus, out.ContentType, out.Bytes = resp.Status, resp.ContentType, len(resp.Body)
	decodeBody(&out, resp, a.cfg.MaxDataBytes)
	if in.MaxRows > 0 {
		out.RowsReturned = limitRows(out.Data, in.MaxRows, &out.Data)
	}
	if resp.Status < 200 || resp.Status > 299 {
		// The contract and transfer are fine; the provider's own service refused or failed the request.
		out.Status = "data_service_error"
		out.Reason = fmt.Sprintf("the provider's data service answered HTTP %d; check path and params", resp.Status)
	}
	out.Visualization = a.visualization(ctx, in, transferID)
	out.Steps = stepsOf(ctx)
	return out, nil
}

// visualization finds the rendering hint of the dataset behind a read; a failure only means there is no hint.
func (a *Access) visualization(ctx context.Context, in QueryInput, transferID string) *Visualization {
	if a.cfg.Viz == nil {
		return nil
	}
	datasetID, provider := in.DatasetID, in.Provider
	if op, _ := a.store.GetOperation(ctx, transferID); op != nil && op.DatasetID != "" {
		datasetID, provider = op.DatasetID, op.ProviderDID
	}
	if datasetID == "" {
		return nil
	}
	if v, ok := a.cfg.Viz.Cached(datasetID); ok {
		return v
	}
	peer, err := a.peers.Resolve(ctx, provider)
	if err != nil {
		return nil
	}
	ds, err := a.conn.PeerDataset(ctx, peer, datasetID)
	if err != nil {
		return nil
	}
	return a.cfg.Viz.Resolve(ds, "")
}

func stepsOf(ctx context.Context) []string { return RecorderFrom(ctx).Steps() }

// withProgress attaches ids and steps already obtained to an error, so the client can resume instead of restarting.
func withProgress(err error, out QueryOutput) error {
	if err == nil {
		return nil
	}
	e := AsError(err)
	d := map[string]any{}
	for k, v := range map[string]string{"negotiation_id": out.NegotiationID, "agreement_id": out.AgreementID, "transfer_id": out.TransferID} {
		if v != "" {
			d[k] = v
		}
	}
	if len(out.Steps) > 0 {
		d["steps"] = out.Steps
	}
	if len(d) > 0 {
		c := *e
		c.Details = d
		return &c
	}
	return e
}

// limitRows cuts the row list of data (root array or a known wrapper key) to max and returns the rows kept.
func limitRows(data any, max int, dst *any) *int {
	cut := func(arr []any) ([]any, int) {
		if len(arr) > max {
			arr = arr[:max]
		}
		return arr, len(arr)
	}
	switch x := data.(type) {
	case []any:
		arr, n := cut(x)
		*dst = arr
		return &n
	case map[string]any:
		for _, k := range []string{"records", "items", "features", "data", "results", "@graph"} {
			if arr, ok := x[k].([]any); ok {
				var n int
				x[k], n = cut(arr)
				return &n
			}
		}
	}
	return nil
}

// ensureTransfer finds or builds a STARTED transfer for the dataset; done=false means status pending/choice.
func (a *Access) ensureTransfer(ctx context.Context, in QueryInput) (QueryOutput, bool, error) {
	out := QueryOutput{Status: "pending"}
	peer, err := a.peers.Resolve(ctx, in.Provider)
	if err != nil {
		return out, false, err
	}
	if op, _ := a.store.FindOperation(ctx, OperationQuery{Kind: OpTransfer, ProviderDID: peer.DID, DatasetID: in.DatasetID,
		States: []string{TrStarted}}); op != nil && in.DistributionID == "" {
		if tr, err := a.conn.GetTransfer(ctx, op.ID); err == nil && tr.State == TrStarted {
			Step(ctx, "reusing STARTED transfer "+op.ID)
			return QueryOutput{Status: "ok", TransferID: op.ID, AgreementID: op.AgreementID}, true, nil
		}
	}
	if !a.cfg.AutoContract {
		return out, false, Errf(CodeNeedsDecision, "no STARTED transfer for dataset %s", in.DatasetID).
			WithHint("auto_contract is off: call negotiate_access and start_transfer first")
	}

	ds, err := a.conn.PeerDataset(ctx, peer, in.DatasetID)
	if err != nil {
		return out, false, err
	}
	dist, choices, err := pickDistribution(ds, in.DistributionID)
	if err != nil {
		return out, false, err
	}
	if dist == nil {
		out.Status = "choose_distribution"
		out.Distributions = choices
		out.Reason = "the dataset has several http+pull distributions; call again with distribution_id"
		return out, false, nil
	}
	Step(ctx, "distribution "+firstNonEmpty(dist.ID, dist.Format)+" ("+dist.Format+")")
	a.cfg.Viz.Resolve(ds, dist.ID)

	total := a.cfg.OrchMaxWait
	if in.WaitSeconds != nil {
		total = min(time.Duration(*in.WaitSeconds)*time.Second, 120*time.Second)
	}
	deadline := a.clock.Now().Add(total)
	ws := int(total.Seconds())
	neg, err := a.neg.NegotiateAccess(ctx, NegotiateInput{Provider: firstNonEmpty(peer.Alias, peer.DID),
		DatasetID: ds.ID, WaitSeconds: &ws})
	out.NegotiationID, out.AgreementID = neg.NegotiationID, neg.AgreementID
	if err != nil {
		return out, false, err
	}
	if neg.Reused {
		Step(ctx, "reusing negotiation "+neg.NegotiationID+" ("+neg.State+")")
	} else {
		Step(ctx, "negotiation "+neg.NegotiationID+" requested")
	}
	if neg.Status != "agreed" {
		out.Reason = "waiting for the provider to approve the contract (state " + neg.State + "); call query_data_service again later"
		return out, false, nil
	}
	Step(ctx, "agreement "+neg.AgreementID)
	ag, err := a.conn.GetAgreement(ctx, neg.AgreementID)
	if err != nil {
		return out, false, err
	}
	remaining := max(deadline.Sub(a.clock.Now()), 5*time.Second)
	tr, err := a.startTransfer(ctx, peer, ag, dist.Format, remaining)
	out.TransferID = tr.TransferID
	if err != nil {
		return out, false, err
	}
	if !tr.Ready {
		out.Reason = "transfer " + tr.TransferID + " is " + tr.State + "; call query_data_service again with transfer_id"
		return out, false, nil
	}
	Step(ctx, "transfer "+tr.TransferID+" STARTED")
	return QueryOutput{Status: "ok", TransferID: tr.TransferID, AgreementID: ag.ID, NegotiationID: neg.NegotiationID}, true, nil
}

func isPull(format string) bool { return strings.Contains(strings.ToLower(format), "pull") }

func pickDistribution(ds Dataset, id string) (*Distribution, []DistributionChoice, error) {
	var pulls []Distribution
	var choices []DistributionChoice
	for _, d := range ds.Distributions {
		if id != "" && d.ID == id {
			if !isPull(d.Format) {
				return nil, nil, Errf(CodeInvalidArgument, "distribution %s is %s; only http+pull can be read", id, d.Format)
			}
			return &d, nil, nil
		}
		if isPull(d.Format) {
			pulls = append(pulls, d)
			// Only readable (http+pull) distributions are offered as choices.
			choices = append(choices, DistributionChoice{ID: d.ID, Title: d.Title, Format: d.Format, Pull: true})
		}
	}
	if id != "" {
		return nil, nil, Errf(CodeNotFound, "distribution %s is not part of dataset %s", id, ds.ID)
	}
	switch len(pulls) {
	case 0:
		return nil, nil, Errf(CodeNotFound, "dataset %s has no http+pull distribution", ds.ID)
	case 1:
		return &pulls[0], nil, nil
	}
	return nil, choices, nil
}

func (a *Access) access(ctx context.Context, transferID string, fresh bool) (DataplaneAccess, error) {
	a.mu.Lock()
	acc, ok := a.tokens[transferID]
	a.mu.Unlock()
	if ok && !fresh {
		return acc, nil
	}
	acc, err := a.conn.DataplaneAccess(ctx, transferID)
	if err != nil {
		return acc, err
	}
	if acc.Token.Empty() || acc.IngressURL == "" {
		return acc, Errf(CodeTransferNotReady, "the dataplane of transfer %s has no pull endpoint yet", transferID)
	}
	a.mu.Lock()
	a.tokens[transferID] = acc
	a.mu.Unlock()
	return acc, nil
}

func (a *Access) forget(transferID string) {
	a.mu.Lock()
	delete(a.tokens, transferID)
	a.mu.Unlock()
}

func (a *Access) fetch(ctx context.Context, transferID string, req DataRequest) (DataResponse, error) {
	acc, err := a.access(ctx, transferID, false)
	if err != nil {
		return DataResponse{}, err
	}
	resp, err := a.conn.FetchData(ctx, acc, req)
	if IsCode(err, CodeTransferNotReady) || IsCode(err, CodeTransferSuspended) {
		// The cached token may be stale (restart, rotation): refresh once.
		a.forget(transferID)
		if acc, err2 := a.access(ctx, transferID, true); err2 == nil {
			resp, err = a.conn.FetchData(ctx, acc, req)
		}
	}
	return resp, err
}

func decodeBody(out *QueryOutput, resp DataResponse, max int) {
	body := resp.Body
	if max > 0 && len(body) > max {
		body = body[:max]
	}
	if strings.Contains(resp.ContentType, "json") || json.Valid(bytes.TrimSpace(body)) {
		var v any
		if err := json.Unmarshal(body, &v); err == nil {
			out.Data = v
			out.RowCount = rowCount(v)
			return
		}
	}
	out.Text = string(body)
}

func rowCount(v any) *int {
	switch x := v.(type) {
	case []any:
		n := len(x)
		return &n
	case map[string]any:
		for _, k := range []string{"records", "items", "features", "data", "results", "@graph"} {
			if arr, ok := x[k].([]any); ok {
				n := len(arr)
				return &n
			}
		}
	}
	return nil
}

type StopTransferInput struct {
	TransferID string `json:"transfer_id" jsonschema:"transfer process URN"`
	Mode       string `json:"mode,omitempty" jsonschema:"complete (default) or terminate"`
	Reason     string `json:"reason,omitempty" jsonschema:"reason sent with a termination"`
}

type StopTransferOutput struct {
	TransferID string `json:"transfer_id"`
	State      string `json:"state"`
}

func (a *Access) StopTransfer(ctx context.Context, in StopTransferInput) (StopTransferOutput, error) {
	if in.Mode != "" && in.Mode != "complete" && in.Mode != "terminate" {
		return StopTransferOutput{}, Errf(CodeInvalidArgument, "mode must be complete or terminate")
	}
	// Idempotent: a transfer that is already over is reported as is.
	if tr, err := a.conn.GetTransfer(ctx, in.TransferID); err == nil && (tr.State == TrCompleted || tr.State == TrTerminated) {
		a.forget(in.TransferID)
		return StopTransferOutput{TransferID: tr.ID, State: tr.State}, nil
	}
	var err error
	switch in.Mode {
	case "", "complete":
		err = a.conn.CompleteTransfer(ctx, in.TransferID)
	case "terminate":
		err = a.conn.TerminateTransfer(ctx, in.TransferID, firstNonEmpty(in.Reason, "stopped by MCP client"))
	default:
		return StopTransferOutput{}, Errf(CodeInvalidArgument, "mode must be complete or terminate")
	}
	if err != nil {
		return StopTransferOutput{}, err
	}
	a.forget(in.TransferID)
	tr, err := a.conn.GetTransfer(ctx, in.TransferID)
	if err != nil {
		return StopTransferOutput{TransferID: in.TransferID}, err
	}
	if op, _ := a.store.GetOperation(ctx, in.TransferID); op != nil {
		now := a.clock.Now()
		op.State, op.UpdatedAt, op.ClosedAt = tr.State, now, &now
		_ = a.store.UpsertOperation(ctx, *op)
	}
	return StopTransferOutput{TransferID: tr.ID, State: tr.State}, nil
}
