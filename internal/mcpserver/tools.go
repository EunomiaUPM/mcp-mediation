package mcpserver

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// URNPattern is the shape of every ds-agent identifier.
const URNPattern = `^urn:[A-Za-z0-9][A-Za-z0-9-]{0,31}:\S+$`

var urnRe = regexp.MustCompile(URNPattern)

func checkURN(field, v string, required bool) error {
	if v == "" {
		if required {
			return core.Errf(core.CodeInvalidArgument, "%s is required", field)
		}
		return nil
	}
	if !urnRe.MatchString(v) || len(v) > 256 {
		return core.Errf(core.CodeInvalidArgument, "%s must be a URN like urn:dataset:…", field)
	}
	return nil
}

func checkText(field, v string, n int) error {
	if len(v) > n || strings.ContainsAny(v, "\r\n\x00") {
		return core.Errf(core.CodeInvalidArgument, "%s is too long or has control characters", field)
	}
	return nil
}

func checkWait(ws *int, hi int) error {
	if ws != nil && (*ws < 0 || *ws > hi) {
		return core.Errf(core.CodeInvalidArgument, "wait_seconds must be between 0 and %d", hi)
	}
	return nil
}

func ptr(f float64) *float64 { return &f }

// prop edits one property of an inferred input schema.
func prop(s *jsonschema.Schema, name string, f func(p *jsonschema.Schema)) {
	if p, ok := s.Properties[name]; ok && p != nil {
		f(p)
	}
}

func urnProp(s *jsonschema.Schema, names ...string) {
	for _, n := range names {
		prop(s, n, func(p *jsonschema.Schema) { p.Pattern = URNPattern })
	}
}

func rangeProp(s *jsonschema.Schema, name string, lo, hi float64) {
	prop(s, name, func(p *jsonschema.Schema) { p.Minimum, p.Maximum = ptr(lo), ptr(hi) })
}

func enumProp(s *jsonschema.Schema, name string, vals ...any) {
	prop(s, name, func(p *jsonschema.Schema) { p.Enum = vals })
}

func providerProp(s *jsonschema.Schema) {
	prop(s, "provider", func(p *jsonschema.Schema) { p.MaxLength = intPtr(512) })
}

func intPtr(i int) *int { return &i }

type StatusInput struct {
	Refresh bool `json:"refresh,omitempty" jsonschema:"run a fresh probe instead of returning the cached state"`
}

func (s *Server) registerTools() {
	register(s, toolSpec{Name: "connector_status", Title: "Connector status", ReadOnly: true, Idempotent: true,
		Description: "State of the connection with the ds-agent (UP, DEGRADED, UNAUTHORIZED, DOWN, UNKNOWN), its " +
			"identity, DSP versions and circuits. Use it first when other tools fail."},
		nil, func(ctx context.Context, in StatusInput) (core.ConnectorStatus, error) {
			if in.Refresh {
				s.monitor.Refresh(ctx)
			}
			return s.monitor.Current(), nil
		})

	register(s, toolSpec{Name: "list_providers", Title: "List providers", ReadOnly: true, Idempotent: true,
		NeedsConnector: true,
		Description:    "Providers this connector can talk to: configured aliases plus onboarded participants."},
		func(in core.ListProvidersInput) error { return checkText("query", in.Query, 200) },
		s.Discovery.ListProviders)

	register(s, toolSpec{Name: "list_datasets", Title: "List datasets", ReadOnly: true, Idempotent: true,
		NeedsConnector: true, Timeout: 30 * time.Second,
		Description: "Search the datasets of a provider catalog (DSP catalog request), paginated. Returns ids, " +
			"titles and formats; call get_dataset_metadata for offers and distributions.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			enumProp(in, "source", "peer", "local")
			rangeProp(in, "limit", 1, 50)
			rangeProp(in, "offset", 0, 100000)
			prop(in, "query", func(p *jsonschema.Schema) { p.MaxLength = intPtr(200) })
		}},
		func(in core.ListDatasetsInput) error {
			if in.Limit < 0 || in.Limit > 50 {
				return core.Errf(core.CodeInvalidArgument, "limit must be between 1 and 50")
			}
			return firstErr(checkText("query", in.Query, 200), checkText("keyword", in.Keyword, 100),
				checkText("provider", in.Provider, 512))
		},
		s.Discovery.ListDatasets)

	register(s, toolSpec{Name: "get_dataset_metadata", Title: "Dataset metadata", ReadOnly: true, Idempotent: true,
		NeedsConnector: true, Timeout: 30 * time.Second,
		Description: "Details of one dataset: description, ODRL offers (summarised), distributions with their " +
			"format (http+pull can be read) and whether this server already holds a contract or transfer for it.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			urnProp(in, "dataset_id")
			enumProp(in, "source", "peer", "local")
		}},
		func(in core.GetDatasetInput) error {
			return firstErr(checkURN("dataset_id", in.DatasetID, true), checkText("provider", in.Provider, 512))
		},
		s.Discovery.GetDataset)

	register(s, toolSpec{Name: "negotiate_access", Title: "Negotiate access", Idempotent: true, NeedsConnector: true,
		Timeout: 150 * time.Second,
		Description: "Request a contract for a dataset by accepting one of its offers as published (no counter-" +
			"offers). The provider approves at its own pace: status pending means call get_negotiation later. " +
			"Reuses an existing agreement or open negotiation for the same dataset.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			urnProp(in, "dataset_id", "offer_id")
			rangeProp(in, "wait_seconds", 0, 120)
		}},
		func(in core.NegotiateInput) error {
			return firstErr(checkURN("dataset_id", in.DatasetID, true), checkURN("offer_id", in.OfferID, false),
				checkWait(in.WaitSeconds, 120), checkText("provider", in.Provider, 512))
		},
		s.Contracting.NegotiateAccess)

	register(s, toolSpec{Name: "get_negotiation", Title: "Negotiation state", ReadOnly: true, Idempotent: true,
		NeedsConnector: true,
		Description:    "State and history of a contract negotiation; returns agreement_id once FINALIZED.",
		Tweak:          func(in *jsonschema.Schema) { urnProp(in, "negotiation_id") }},
		func(in core.GetNegotiationInput) error { return checkURN("negotiation_id", in.NegotiationID, true) },
		s.Contracting.GetNegotiation)

	register(s, toolSpec{Name: "list_agreements", Title: "List agreements", ReadOnly: true, Idempotent: true,
		NeedsConnector: true,
		Description:    "Contract agreements held by this connector, optionally filtered by provider or dataset.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			urnProp(in, "dataset_id")
			rangeProp(in, "limit", 1, 50)
		}},
		func(in core.ListAgreementsInput) error {
			return firstErr(checkURN("dataset_id", in.DatasetID, false), checkText("cursor", in.Cursor, 512),
				checkText("provider", in.Provider, 512))
		},
		s.Contracting.ListAgreements)

	register(s, toolSpec{Name: "start_transfer", Title: "Start transfer", Idempotent: true, NeedsConnector: true,
		Timeout: 90 * time.Second,
		Description: "Open an http+pull transfer on an agreement (the provider starts it automatically). Reuses a " +
			"running transfer for the same agreement.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			urnProp(in, "agreement_id")
			rangeProp(in, "wait_seconds", 0, 60)
		}},
		func(in core.StartTransferInput) error {
			return firstErr(checkURN("agreement_id", in.AgreementID, true), checkWait(in.WaitSeconds, 60),
				checkText("provider", in.Provider, 512))
		},
		s.Access.StartTransfer)

	register(s, toolSpec{Name: "get_transfer", Title: "Transfer state", ReadOnly: true, Idempotent: true,
		NeedsConnector: true,
		Description:    "State of a transfer and of its dataplane (whether data can be pulled). Never returns tokens.",
		Tweak:          func(in *jsonschema.Schema) { urnProp(in, "transfer_id") }},
		func(in core.GetTransferInput) error { return checkURN("transfer_id", in.TransferID, true) },
		s.Access.GetTransfer)

	register(s, toolSpec{Name: "query_data_service", Title: "Query data", ReadOnly: true, NeedsConnector: true,
		Timeout: 180 * time.Second, UI: DataViewURI,
		Description: "Read data of a dataset through the connector dataplane. With dataset_id it does everything " +
			"needed: picks the http+pull distribution (asks with choose_distribution if there are several), " +
			"negotiates the contract, starts the transfer and reads. With transfer_id it reads an open transfer. " +
			"path and params are forwarded to the provider's data service; status data_service_error means that " +
			"service answered a non-2xx http_status. Use max_rows to keep answers small. On failure, error.details " +
			"keeps the agreement_id and transfer_id already obtained. visualization, when present, is how the " +
			"provider (or this server) suggests charting the rows; hosts with MCP Apps show them as a table and chart.",
		Tweak: func(in *jsonschema.Schema) {
			providerProp(in)
			urnProp(in, "transfer_id", "dataset_id", "distribution_id")
			rangeProp(in, "wait_seconds", 0, 120)
			rangeProp(in, "max_rows", 1, 1000)
			prop(in, "path", func(p *jsonschema.Schema) { p.MaxLength = intPtr(512) })
		}},
		func(in core.QueryInput) error {
			if in.TransferID == "" && in.DatasetID == "" {
				return core.Errf(core.CodeInvalidArgument, "pass transfer_id, or dataset_id")
			}
			return firstErr(checkURN("transfer_id", in.TransferID, false), checkURN("dataset_id", in.DatasetID, false),
				checkURN("distribution_id", in.DistributionID, false), checkWait(in.WaitSeconds, 120),
				checkText("provider", in.Provider, 512), core.ValidateDataRequest(in.Path, in.Params))
		},
		s.Access.QueryDataService)

	register(s, toolSpec{Name: "stop_transfer", Title: "Stop transfer", Destructive: true, NeedsConnector: true,
		Description: "Complete (default) or terminate a transfer; its data can no longer be read afterwards.",
		Tweak: func(in *jsonschema.Schema) {
			urnProp(in, "transfer_id")
			enumProp(in, "mode", "complete", "terminate")
			prop(in, "reason", func(p *jsonschema.Schema) { p.MaxLength = intPtr(300) })
		}},
		func(in core.StopTransferInput) error {
			return firstErr(checkURN("transfer_id", in.TransferID, true), checkText("reason", in.Reason, 300))
		},
		s.Access.StopTransfer)
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
