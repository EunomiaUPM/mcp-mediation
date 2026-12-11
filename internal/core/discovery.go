package core

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

type DiscoveryConfig struct {
	CacheTTL         time.Duration
	MaxLimit         int
	IncludeRawOffers bool
	Viz              *Visualizations
}

// Discovery implements list_providers, list_datasets and get_dataset_metadata.
type Discovery struct {
	conn  Connector
	peers *Peers
	store Store
	clock Clock
	cfg   DiscoveryConfig

	mu    sync.Mutex
	cache map[string]cachedCatalog
}

type cachedCatalog struct {
	at  time.Time
	cat Catalog
}

func NewDiscovery(conn Connector, peers *Peers, store Store, clock Clock, cfg DiscoveryConfig) *Discovery {
	if cfg.MaxLimit <= 0 {
		cfg.MaxLimit = 50
	}
	return &Discovery{conn: conn, peers: peers, store: store, clock: clock, cfg: cfg, cache: map[string]cachedCatalog{}}
}

type ListProvidersInput struct {
	Query string `json:"query,omitempty" jsonschema:"optional case-insensitive filter on alias, nick or DID"`
}

type ListProvidersOutput struct {
	Providers []ProviderView `json:"providers"`
}

func (d *Discovery) ListProviders(ctx context.Context, in ListProvidersInput) (ListProvidersOutput, error) {
	ps, err := d.peers.List(ctx, in.Query)
	if err != nil {
		return ListProvidersOutput{}, err
	}
	return ListProvidersOutput{Providers: ps}, nil
}

type ListDatasetsInput struct {
	Provider string `json:"provider,omitempty" jsonschema:"provider alias or DID; optional when only one provider is configured"`
	Source   string `json:"source,omitempty" jsonschema:"peer (default) reads the provider catalog over DSP; local lists this connector's own catalog"`
	Query    string `json:"query,omitempty" jsonschema:"free text matched against title and description"`
	Keyword  string `json:"keyword,omitempty" jsonschema:"exact keyword"`
	Limit    int    `json:"limit,omitempty" jsonschema:"page size, 1-50, default 20"`
	Offset   int    `json:"offset,omitempty" jsonschema:"items to skip, default 0"`
	NoCache  bool   `json:"no_cache,omitempty" jsonschema:"bypass the catalog cache"`
}

type DatasetSummary struct {
	ID               string   `json:"id"`
	Title            string   `json:"title,omitempty"`
	Description      string   `json:"description,omitempty"`
	Keywords         []string `json:"keywords,omitempty"`
	Themes           []string `json:"themes,omitempty"`
	OffersCount      int      `json:"offers_count"`
	HasDistributions bool     `json:"has_distributions"`
	PullFormats      []string `json:"formats,omitempty"`
	// Readable is the number of http+pull distributions: 0 means query_data_service cannot read the dataset.
	Readable int `json:"readable_distributions"`
}

type ListDatasetsOutput struct {
	Provider   string           `json:"provider"`
	Source     string           `json:"source"`
	Total      int              `json:"total"`
	Offset     int              `json:"offset"`
	Limit      int              `json:"limit"`
	Datasets   []DatasetSummary `json:"datasets"`
	NextOffset *int             `json:"next_offset,omitempty"`
}

func (d *Discovery) catalog(ctx context.Context, peer Peer, noCache bool) (Catalog, error) {
	d.mu.Lock()
	c, ok := d.cache[peer.DID]
	d.mu.Unlock()
	if ok && !noCache && d.clock.Now().Sub(c.at) < d.cfg.CacheTTL {
		return c.cat, nil
	}
	cat, err := d.conn.PeerCatalog(ctx, peer, noCache)
	if err != nil {
		return Catalog{}, err
	}
	d.mu.Lock()
	d.cache[peer.DID] = cachedCatalog{at: d.clock.Now(), cat: cat}
	d.mu.Unlock()
	return cat, nil
}

func (d *Discovery) ListDatasets(ctx context.Context, in ListDatasetsInput) (ListDatasetsOutput, error) {
	if in.Limit <= 0 {
		in.Limit = 20
	}
	if in.Limit > d.cfg.MaxLimit {
		in.Limit = d.cfg.MaxLimit
	}
	if in.Offset < 0 {
		return ListDatasetsOutput{}, Errf(CodeInvalidArgument, "offset must be >= 0")
	}
	var all []Dataset
	out := ListDatasetsOutput{Source: in.Source, Offset: in.Offset, Limit: in.Limit}
	switch in.Source {
	case "", "peer":
		out.Source = "peer"
		peer, err := d.peers.Resolve(ctx, in.Provider)
		if err != nil {
			return out, err
		}
		out.Provider = firstNonEmpty(peer.Alias, peer.DID)
		cat, err := d.catalog(ctx, peer, in.NoCache)
		if err != nil {
			return out, err
		}
		all = cat.Datasets
	case "local":
		out.Provider = "self"
		ds, err := d.allLocal(ctx)
		if err != nil {
			return out, err
		}
		all = ds
	default:
		return out, Errf(CodeInvalidArgument, "source must be peer or local")
	}

	filtered := make([]Dataset, 0, len(all))
	q := fold(in.Query)
	for _, ds := range all {
		if q != "" && !strings.Contains(fold(ds.Title+" "+ds.Description+" "+strings.Join(ds.Keywords, " ")), q) {
			continue
		}
		if in.Keyword != "" && !containsFold(ds.Keywords, in.Keyword) {
			continue
		}
		filtered = append(filtered, ds)
	}
	out.Total = len(filtered)
	end := min(in.Offset+in.Limit, len(filtered))
	out.Datasets = []DatasetSummary{}
	for i := in.Offset; i < end; i++ {
		out.Datasets = append(out.Datasets, summarize(filtered[i]))
	}
	if end < len(filtered) {
		n := end
		out.NextOffset = &n
	}
	return out, nil
}

func (d *Discovery) allLocal(ctx context.Context) ([]Dataset, error) {
	var all []Dataset
	cursor := ""
	for range 20 { // bounded: at most 20 pages of 100
		p, err := d.conn.LocalDatasets(ctx, PageReq{Limit: 100, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
		if p.NextCursor == "" || len(p.Items) == 0 {
			break
		}
		cursor = p.NextCursor
	}
	return all, nil
}

func summarize(ds Dataset) DatasetSummary {
	s := DatasetSummary{ID: ds.ID, Title: ds.Title, Description: truncate(ds.Description, 280), Keywords: ds.Keywords,
		Themes: ds.Themes, OffersCount: len(ds.Offers), HasDistributions: len(ds.Distributions) > 0}
	seen := map[string]bool{}
	for _, dist := range ds.Distributions {
		if isPull(dist.Format) {
			s.Readable++
		}
		if dist.Format != "" && !seen[dist.Format] {
			seen[dist.Format] = true
			s.PullFormats = append(s.PullFormats, dist.Format)
		}
	}
	return s
}

type GetDatasetInput struct {
	DatasetID string `json:"dataset_id" jsonschema:"dataset URN as returned by list_datasets"`
	Provider  string `json:"provider,omitempty" jsonschema:"provider alias or DID; optional with a single provider"`
	Source    string `json:"source,omitempty" jsonschema:"peer (default) or local"`
}

type ContractStatus struct {
	AgreementID   string `json:"agreement_id,omitempty"`
	NegotiationID string `json:"negotiation_id,omitempty"`
	TransferID    string `json:"transfer_id,omitempty"`
	TransferState string `json:"transfer_state,omitempty"`
}

type GetDatasetOutput struct {
	Dataset
	Provider       string         `json:"provider"`
	ContractStatus ContractStatus `json:"contract_status"`
}

func (d *Discovery) GetDataset(ctx context.Context, in GetDatasetInput) (GetDatasetOutput, error) {
	var out GetDatasetOutput
	switch in.Source {
	case "", "peer":
		peer, err := d.peers.Resolve(ctx, in.Provider)
		if err != nil {
			return out, err
		}
		ds, err := d.conn.PeerDataset(ctx, peer, in.DatasetID)
		if err != nil {
			return out, err
		}
		if d.cfg.Viz != nil {
			ds.Visualization = d.cfg.Viz.Resolve(ds, "")
		}
		out.Dataset, out.Provider = ds, firstNonEmpty(peer.Alias, peer.DID)
		out.ContractStatus = d.contractStatus(ctx, peer.DID, in.DatasetID)
	case "local":
		ds, err := d.conn.LocalDataset(ctx, in.DatasetID)
		if err != nil {
			return out, err
		}
		out.Dataset, out.Provider = ds, "self"
	default:
		return out, Errf(CodeInvalidArgument, "source must be peer or local")
	}
	if !d.cfg.IncludeRawOffers {
		for i := range out.Offers {
			out.Offers[i].Raw = nil
		}
	}
	return out, nil
}

func (d *Discovery) contractStatus(ctx context.Context, did, datasetID string) ContractStatus {
	var cs ContractStatus
	if d.store == nil {
		return cs
	}
	if op, _ := d.store.FindOperation(ctx, OperationQuery{Kind: OpNegotiation, ProviderDID: did, DatasetID: datasetID,
		States: []string{NegFinalized, NegRequested, NegOffered, NegAccepted, NegAgreed, NegVerified}}); op != nil {
		cs.NegotiationID, cs.AgreementID = op.ID, op.AgreementID
	}
	if op, _ := d.store.FindOperation(ctx, OperationQuery{Kind: OpTransfer, ProviderDID: did, DatasetID: datasetID,
		States: []string{TrStarted, TrRequested, TrSuspended}}); op != nil {
		cs.TransferID, cs.TransferState = op.ID, op.State
		if cs.AgreementID == "" {
			cs.AgreementID = op.AgreementID
		}
	}
	return cs
}

// fold lower-cases and strips accents for matching.
func fold(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	r, _, _ := transform.String(t, s)
	return strings.ToLower(strings.TrimSpace(r))
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
