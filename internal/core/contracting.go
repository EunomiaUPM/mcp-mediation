package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"
)

type ContractingConfig struct {
	AutoVerify   bool
	AcceptOffers bool // accept a provider OFFERED message carrying the terms we asked for
	MaxWait      time.Duration
	Poll         Backoff
	Initiator    string // "mcp" tags every process this server opens (eunomia:agent)
}

// Contracting implements negotiate_access, get_negotiation and list_agreements.
type Contracting struct {
	conn  Connector
	peers *Peers
	store Store
	clock Clock
	log   *slog.Logger
	cfg   ContractingConfig
}

func NewContracting(conn Connector, peers *Peers, store Store, clock Clock, log *slog.Logger, cfg ContractingConfig) *Contracting {
	if cfg.Initiator == "" {
		cfg.Initiator = "mcp"
	}
	return &Contracting{conn: conn, peers: peers, store: store, clock: clock, log: log, cfg: cfg}
}

type NegotiateInput struct {
	Provider    string `json:"provider,omitempty" jsonschema:"provider alias or DID; optional with a single provider"`
	DatasetID   string `json:"dataset_id" jsonschema:"dataset URN"`
	OfferID     string `json:"offer_id,omitempty" jsonschema:"offer URN from get_dataset_metadata; defaults to the dataset's first offer"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the provider, 0-120, default 30"`
}

type NegotiateOutput struct {
	NegotiationID string          `json:"negotiation_id"`
	State         string          `json:"state"`
	Status        string          `json:"status"` // agreed | pending | needs_decision | terminated
	AgreementID   string          `json:"agreement_id,omitempty"`
	OfferID       string          `json:"offer_id,omitempty"`
	Reused        bool            `json:"reused,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	History       []HistoryEntry  `json:"history,omitempty"`
	CounterOffer  json.RawMessage `json:"counter_offer,omitempty"`
}

var negOpen = []string{NegRequested, NegOffered, NegAccepted, NegAgreed, NegVerified}

func (c *Contracting) waitBudget(ws *int, def time.Duration) time.Duration {
	if ws == nil {
		return def
	}
	return min(time.Duration(*ws)*time.Second, c.cfg.MaxWait)
}

// NegotiateAccess requests the dataset's offer and waits for the provider's decision.
func (c *Contracting) NegotiateAccess(ctx context.Context, in NegotiateInput) (NegotiateOutput, error) {
	peer, err := c.peers.Resolve(ctx, in.Provider)
	if err != nil {
		return NegotiateOutput{}, err
	}
	budget := c.waitBudget(in.WaitSeconds, 30*time.Second)

	// Idempotency: reuse an agreement or an open negotiation for the same dataset.
	q := OperationQuery{Kind: OpNegotiation, ProviderDID: peer.DID, DatasetID: in.DatasetID, OfferID: in.OfferID}
	q.States = []string{NegFinalized}
	if op, _ := c.store.FindOperation(ctx, q); op != nil && op.AgreementID != "" {
		return NegotiateOutput{NegotiationID: op.ID, State: op.State, Status: "agreed", AgreementID: op.AgreementID,
			OfferID: op.OfferID, Reused: true}, nil
	}
	q.States = negOpen
	if op, _ := c.store.FindOperation(ctx, q); op != nil {
		out, err := c.drive(ctx, *op, budget)
		out.Reused = true
		return out, err
	}

	// The offer is re-read from the provider catalog; the LLM only names it.
	ds, err := c.conn.PeerDataset(ctx, peer, in.DatasetID)
	if err != nil {
		return NegotiateOutput{}, err
	}
	offer, err := pickOffer(ds, in.OfferID)
	if err != nil {
		return NegotiateOutput{}, err
	}
	if offer.Target == "" {
		offer.Target = ds.ID
	}
	n, err := c.conn.RequestContract(ctx, peer, offer)
	if err != nil {
		return NegotiateOutput{}, err
	}
	if err := c.conn.TagNegotiation(ctx, n.ID, initiatorProps(c.cfg.Initiator)); err != nil {
		c.log.Warn("tagging negotiation failed", "negotiation", n.ID, "error", err)
	}
	now := c.clock.Now()
	op := Operation{ID: n.ID, Kind: OpNegotiation, ProviderDID: peer.DID, DatasetID: ds.ID, OfferID: offer.ID,
		State: firstNonEmpty(n.State, NegRequested), Initiator: c.cfg.Initiator, InvocationID: InvocationID(ctx),
		CreatedAt: now, UpdatedAt: now}
	if err := c.store.UpsertOperation(ctx, op); err != nil {
		c.log.Warn("storing operation failed", "error", err)
	}
	return c.drive(ctx, op, budget)
}

func initiatorProps(initiator string) map[string]any {
	return map[string]any{"eunomia:agent": initiator}
}

func pickOffer(ds Dataset, offerID string) (Offer, error) {
	if len(ds.Offers) == 0 {
		return Offer{}, Errf(CodeNotFound, "dataset %s has no offers in the provider catalog", ds.ID)
	}
	if offerID == "" {
		return ds.Offers[0], nil
	}
	for _, o := range ds.Offers {
		if o.ID == offerID {
			return o, nil
		}
	}
	return Offer{}, Errf(CodeNotFound, "offer %s is not offered for dataset %s", offerID, ds.ID).
		WithHint("call get_dataset_metadata to see the current offers")
}

// drive polls the negotiation, acknowledging protocol steps that need no decision, until a stable state.
func (c *Contracting) drive(ctx context.Context, op Operation, budget time.Duration) (NegotiateOutput, error) {
	deadline := c.clock.Now().Add(budget)
	verified := false
	accepted := false
	for {
		remaining := max(deadline.Sub(c.clock.Now()), 0)
		n, _, err := WaitUntil(ctx, c.clock, remaining, c.cfg.Poll,
			func(ctx context.Context) (Negotiation, error) { return c.conn.GetNegotiation(ctx, op.ID) },
			func(n Negotiation) bool {
				switch n.State {
				case NegFinalized, NegTerminated:
					return true
				case NegAgreed:
					return c.cfg.AutoVerify && !verified
				case NegOffered:
					return !accepted
				}
				return false
			})
		if err != nil {
			return NegotiateOutput{NegotiationID: op.ID, State: op.State, Status: "pending"}, err
		}
		op.State, op.StateReason, op.UpdatedAt = n.State, n.Error, c.clock.Now()
		switch {
		case n.State == NegAgreed && c.cfg.AutoVerify && !verified:
			// DSP 8.3: the consumer acknowledges the agreement; this is protocol, not a policy decision.
			if err := c.conn.VerifyAgreement(ctx, op.ID); err != nil {
				return c.finish(ctx, op, "pending", err)
			}
			verified = true
			continue
		case n.State == NegOffered && !accepted:
			if !c.cfg.AcceptOffers {
				return c.finish(ctx, op, "needs_decision", nil)
			}
			// No counter-offers are made; the provider's offer for the requested target is accepted.
			if err := c.conn.AcceptOffer(ctx, op.ID); err != nil {
				return c.finish(ctx, op, "pending", err)
			}
			accepted = true
			continue
		case n.State == NegFinalized:
			ag, err := c.conn.AgreementForNegotiation(ctx, op.ID)
			if err != nil {
				return c.finish(ctx, op, "pending", err)
			}
			op.AgreementID = ag.ID
			now := c.clock.Now()
			op.ClosedAt = &now
			return c.finish(ctx, op, "agreed", nil)
		case n.State == NegTerminated:
			now := c.clock.Now()
			op.ClosedAt = &now
			out, _ := c.finish(ctx, op, "terminated", nil)
			return out, Errf(CodePolicyRejected, "the provider terminated the negotiation%s", suffix(n.Error))
		default:
			return c.finish(ctx, op, "pending", nil)
		}
	}
}

func (c *Contracting) finish(ctx context.Context, op Operation, status string, err error) (NegotiateOutput, error) {
	if serr := c.store.UpsertOperation(ctx, op); serr != nil {
		c.log.Warn("storing operation failed", "error", serr)
	}
	out := NegotiateOutput{NegotiationID: op.ID, State: op.State, Status: status, AgreementID: op.AgreementID,
		OfferID: op.OfferID, Reason: op.StateReason}
	if status == "pending" && err == nil {
		out.Reason = "the provider has not decided yet; it approves at its own pace. Call get_negotiation or retry later."
	}
	return out, err
}

func suffix(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

type GetNegotiationInput struct {
	NegotiationID string `json:"negotiation_id" jsonschema:"negotiation process URN"`
}

func (c *Contracting) GetNegotiation(ctx context.Context, in GetNegotiationInput) (NegotiateOutput, error) {
	n, err := c.conn.GetNegotiation(ctx, in.NegotiationID)
	if err != nil {
		return NegotiateOutput{}, err
	}
	out := NegotiateOutput{NegotiationID: n.ID, State: n.State, Reason: n.Error}
	switch n.State {
	case NegFinalized:
		out.Status = "agreed"
		if ag, err := c.conn.AgreementForNegotiation(ctx, n.ID); err == nil {
			out.AgreementID = ag.ID
		}
	case NegTerminated:
		out.Status = "terminated"
	default:
		out.Status = "pending"
	}
	if h, err := c.conn.NegotiationHistory(ctx, n.ID); err == nil {
		out.History = h
	}
	if op, _ := c.store.GetOperation(ctx, n.ID); op != nil {
		out.OfferID = op.OfferID
		if op.State != n.State || (out.AgreementID != "" && op.AgreementID == "") {
			op.State, op.AgreementID, op.UpdatedAt = n.State, firstNonEmpty(out.AgreementID, op.AgreementID), c.clock.Now()
			_ = c.store.UpsertOperation(ctx, *op)
		}
	}
	return out, nil
}

type ListAgreementsInput struct {
	Provider  string `json:"provider,omitempty" jsonschema:"provider alias or DID"`
	DatasetID string `json:"dataset_id,omitempty" jsonschema:"only agreements on this dataset"`
	Limit     int    `json:"limit,omitempty" jsonschema:"1-50, default 20"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"next_cursor of a previous page"`
}

type ListAgreementsOutput struct {
	Agreements []Agreement `json:"agreements"`
	Total      int         `json:"total"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

func (c *Contracting) ListAgreements(ctx context.Context, in ListAgreementsInput) (ListAgreementsOutput, error) {
	f := AgreementFilter{DatasetID: in.DatasetID}
	if in.Provider != "" {
		p, err := c.peers.Resolve(ctx, in.Provider)
		if err != nil {
			return ListAgreementsOutput{}, err
		}
		f.ProviderDID = p.DID
	}
	limit := in.Limit
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	page, err := c.conn.ListAgreements(ctx, f, PageReq{Limit: limit, Cursor: in.Cursor})
	if err != nil {
		return ListAgreementsOutput{}, err
	}
	items := slices.DeleteFunc(page.Items, func(a Agreement) bool {
		return (f.DatasetID != "" && a.DatasetID != f.DatasetID) || (f.ProviderDID != "" && a.ProviderDID != f.ProviderDID)
	})
	if items == nil {
		items = []Agreement{}
	}
	return ListAgreementsOutput{Agreements: items, Total: page.Total, NextCursor: page.NextCursor}, nil
}
