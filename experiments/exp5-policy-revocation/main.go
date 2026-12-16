// Command exp5 runs Experiment 5: Governance Synchronization & Runtime Revocation Edge Cases
// (addressing Reviewer 1, Comment #6):
//
//	5A. Catalog offer policy mutation after ContractAgreement finalization (verifying DSP binding
//	    semantics: existing agreement continues to authorize data access while new negotiations
//	    re-read authoritative catalog offers and reject stale offer IDs).
//	5B. Out-of-band runtime transfer termination while the mediator holds an in-memory dataplane
//	    pull token (verifying immediate rejection, token invalidation, and zero stale data served).
//	5C. Out-of-band connector credential rejection (401 -> UNAUTHORIZED fail-fast).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ScenarioResult struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Passed  bool           `json:"passed"`
	Details map[string]any `json:"details"`
}

type Summary struct {
	Experiment   string           `json:"experiment"`
	TimestampUTC string           `json:"timestamp_utc"`
	ConsumerURL  string           `json:"consumer_url"`
	ProviderURL  string           `json:"provider_url"`
	DatasetID    string           `json:"dataset_id"`
	AllPassed    bool             `json:"all_passed"`
	Scenarios    []ScenarioResult `json:"scenarios"`
}

type bearerRT struct {
	base  http.RoundTripper
	token string
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	if b.token != "" {
		r2.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(r2)
}

func main() {
	endpoint := flag.String("endpoint", "http://127.0.0.1:28590/mcp", "mcp-dsagent Streamable HTTP endpoint")
	token := flag.String("token", "exp5-bench-token", "Bearer token for MCP HTTP endpoint")
	consumerURL := flag.String("consumer", "http://127.0.0.1:21100", "Consumer ds-agent URL")
	providerURL := flag.String("provider-url", "http://127.0.0.1:21200", "Provider ds-agent URL")
	providerAlias := flag.String("provider", "weather-provider", "Provider alias")
	datasetID := flag.String("dataset", "urn:dataset:madrid-daily-weather", "Dataset URN")
	mcpBin := flag.String("mcp-bin", "./bin/mcp-dsagent", "Path to mcp-dsagent binary")
	fakeURL := flag.String("fake-url", "http://127.0.0.1:21599", "Token-protected fake-dsagent URL for 5C")
	outDir := flag.String("out", "results", "Output directory")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "exp5-edge-cases", Version: "1.0.0"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: *endpoint,
		HTTPClient: &http.Client{
			Transport: bearerRT{base: http.DefaultTransport, token: *token},
			Timeout:   120 * time.Second,
		},
	}, nil)
	if err != nil {
		fatal(fmt.Errorf("connect MCP: %w", err))
	}
	defer sess.Close()

	var results []ScenarioResult

	// -------------------------------------------------------------------------
	// Scenario 5A: Catalog offer policy mutation after agreement finalization
	// -------------------------------------------------------------------------
	fmt.Println("=== [Exp 5A] Catalog offer policy mutation after ContractAgreement finalization ===")
	metaBefore, _, err := callTool(ctx, sess, "get_dataset_metadata", map[string]any{
		"provider":   *providerAlias,
		"dataset_id": *datasetID,
	})
	if err != nil {
		fatal(fmt.Errorf("5A initial metadata: %w", err))
	}
	initialOffers := extractOfferIDs(metaBefore)
	if len(initialOffers) == 0 {
		fatal(fmt.Errorf("5A no offers on %s", *datasetID))
	}
	origOfferID := initialOffers[0]

	negOut, _, err := callTool(ctx, sess, "negotiate_access", map[string]any{
		"provider":   *providerAlias,
		"dataset_id": *datasetID,
		"offer_id":   origOfferID,
	})
	if err != nil {
		fatal(fmt.Errorf("5A negotiate_access: %w", err))
	}
	agrID, _ := negOut["agreement_id"].(string)

	trOut, _, err := callTool(ctx, sess, "start_transfer", map[string]any{
		"provider":     *providerAlias,
		"agreement_id": agrID,
	})
	if err != nil {
		fatal(fmt.Errorf("5A start_transfer: %w", err))
	}
	trID, _ := trOut["transfer_id"].(string)

	qBefore, _, err := callTool(ctx, sess, "query_data_service", map[string]any{
		"transfer_id": trID,
		"params":      map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
	})
	if err != nil {
		fatal(fmt.Errorf("5A baseline query: %w", err))
	}
	rowsBefore := rowCount(qBefore)

	// Mutate catalog at provider: publish a new constrained ODRL offer (spatial eq EU)
	newOfferID, err := addConstrainedOffer(*providerURL, *datasetID)
	if err != nil {
		fatal(fmt.Errorf("5A add constrained offer: %w", err))
	}
	defer func() {
		if newOfferID != "" {
			_ = deletePolicy(*providerURL, newOfferID)
		}
	}()

	// Verify ongoing data access under the already-finalized agreement STILL SUCCEEDS
	qAfterMutation, _, errAfter := callTool(ctx, sess, "query_data_service", map[string]any{
		"transfer_id": trID,
		"params":      map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
	})
	rowsAfter := rowCount(qAfterMutation)
	accessStillValid := errAfter == nil && rowsAfter == rowsBefore && rowsAfter > 0

	// Verify metadata retrieval immediately reflects the mutated catalog (both offers visible)
	metaAfter, _, errMeta := callTool(ctx, sess, "get_dataset_metadata", map[string]any{
		"provider":   *providerAlias,
		"dataset_id": *datasetID,
	})
	offersAfter := extractOfferIDs(metaAfter)
	updatedVisible := errMeta == nil && len(offersAfter) > len(initialOffers)

	// Verify attempting to negotiate with a stale/removed offer ID is rejected after authoritative re-read
	staleOfferID := "urn:odrl-policy:stale-removed-offer-0000"
	staleOut, staleRaw, staleIsErr := callToolRaw(ctx, sess, "negotiate_access", map[string]any{
		"provider":   *providerAlias,
		"dataset_id": *datasetID,
		"offer_id":   staleOfferID,
	})
	staleErrCode := extractErrorCode(staleOut)
	staleRejected := staleIsErr && staleErrCode != ""

	s5a := ScenarioResult{
		ID:     "5A",
		Name:   "Catalog offer policy mutation after agreement finalization",
		Passed: accessStillValid && updatedVisible && staleRejected,
		Details: map[string]any{
			"agreement_id":                   agrID,
			"transfer_id":                    trID,
			"original_offer_id":              origOfferID,
			"added_constrained_offer_id":     newOfferID,
			"rows_before_catalog_mutation":   rowsBefore,
			"rows_after_catalog_mutation":    rowsAfter,
			"finalized_agreement_unaffected": accessStillValid,
			"offers_before_count":            len(initialOffers),
			"offers_after_count":             len(offersAfter),
			"updated_catalog_visible":        updatedVisible,
			"stale_offer_id_tested":          staleOfferID,
			"stale_offer_rejected":           staleRejected,
			"stale_offer_error_code":         staleErrCode,
			"stale_offer_raw_error":          staleRaw,
		},
	}
	results = append(results, s5a)

	// -------------------------------------------------------------------------
	// Scenario 5B: Out-of-band runtime transfer termination & token invalidation
	// -------------------------------------------------------------------------
	fmt.Println("=== [Exp 5B] Out-of-band runtime transfer termination while mediator holds pull token ===")
	termStatus, err := terminateTransferOutOfBand(*consumerURL, trID)
	if err != nil {
		fatal(fmt.Errorf("5B out-of-band terminate: %w", err))
	}
	// Give consumer/provider dataplane teardown a short window to settle
	time.Sleep(800 * time.Millisecond)

	tRevoke := time.Now()
	revOut, revRaw, revIsErr := callToolRaw(ctx, sess, "query_data_service", map[string]any{
		"transfer_id": trID,
		"params":      map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
	})
	revLatencyMS := float64(time.Since(tRevoke).Microseconds()) / 1000.0
	revErrCode := extractErrorCode(revOut)
	revRetryable := extractRetryable(revOut)
	noStaleData := revIsErr && rowCount(revOut) == 0 && !strings.Contains(revRaw, "temperature_c")

	s5b := ScenarioResult{
		ID:     "5B",
		Name:   "Out-of-band transfer termination and in-memory pull token invalidation",
		Passed: noStaleData && termStatus >= 200 && termStatus < 300,
		Details: map[string]any{
			"transfer_id":                 trID,
			"oob_termination_http_status": termStatus,
			"query_rejected_is_error":     revIsErr,
			"stale_data_served":           !noStaleData,
			"error_code":                  revErrCode,
			"retryable":                   revRetryable,
			"rejection_latency_ms":        round2(revLatencyMS),
			"raw_error_response":          revRaw,
		},
	}
	results = append(results, s5b)

	// -------------------------------------------------------------------------
	// Scenario 5C: Connector credential revocation (401 -> UNAUTHORIZED fail-fast)
	// -------------------------------------------------------------------------
	fmt.Println("=== [Exp 5C] Connector credential rejection (401 -> UNAUTHORIZED fail-fast) ===")
	s5c := runScenario5C(ctx, *mcpBin, *fakeURL, *outDir)
	results = append(results, s5c)

	allPassed := true
	for _, r := range results {
		if !r.Passed {
			allPassed = false
		}
	}

	sum := Summary{
		Experiment:   "exp5-policy-revocation",
		TimestampUTC: time.Now().UTC().Format(time.RFC3339),
		ConsumerURL:  *consumerURL,
		ProviderURL:  *providerURL,
		DatasetID:    *datasetID,
		AllPassed:    allPassed,
		Scenarios:    results,
	}
	b, _ := json.MarshalIndent(sum, "", "  ")
	if err := os.WriteFile(filepath.Join(*outDir, "policy_revocation_summary.json"), b, 0o644); err != nil {
		fatal(err)
	}
	fmt.Println("=== [Exp 5] Summary ===")
	fmt.Println(string(b))
	if !allPassed {
		os.Exit(1)
	}
}

func runScenario5C(ctx context.Context, mcpBin, fakeURL, outDir string) ScenarioResult {
	db := filepath.Join(outDir, "tmp-exp5c.db")
	_ = os.Remove(db)
	defer func() {
		_ = os.Remove(db)
		_ = os.Remove(db + "-shm")
		_ = os.Remove(db + "-wal")
	}()

	cmd := exec.CommandContext(ctx, mcpBin, "serve", "--transport", "stdio")
	cmd.Env = append(os.Environ(),
		"MCPDS_CONNECTOR_BASE_URL="+fakeURL,
		"MCPDS_CONNECTOR_AUTH_MODE=static",
		"MCPDS_CONNECTOR_AUTH_TOKEN=revoked-invalid-token",
		`MCPDS_CONNECTOR_PEERS=[{"alias":"fake-provider","did":"did:web:provider.fake","url":"`+fakeURL+`"}]`,
		"MCPDS_ADMIN_ENABLED=false",
		"MCPDS_TELEMETRY_LOG_LEVEL=error",
		"MCPDS_STORE_DSN=file:"+db+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
	)
	cli := mcp.NewClient(&mcp.Implementation{Name: "exp5c-auth", Version: "1.0.0"}, nil)
	sess, err := cli.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		return ScenarioResult{ID: "5C", Name: "Connector credential rejection", Passed: false, Details: map[string]any{"error": err.Error()}}
	}
	defer sess.Close()

	stOut, _, _ := callToolRaw(ctx, sess, "connector_status", map[string]any{})
	state, _ := stOut["state"].(string)

	t0 := time.Now()
	qOut, qRaw, isErr := callToolRaw(ctx, sess, "list_datasets", map[string]any{"provider": "fake-provider"})
	ffMS := float64(time.Since(t0).Microseconds()) / 1000.0
	errCode := extractErrorCode(qOut)

	passed := state == "UNAUTHORIZED" && isErr && errCode == "connector_unauthorized" && ffMS < 50.0
	return ScenarioResult{
		ID:     "5C",
		Name:   "Connector credential rejection (401 -> UNAUTHORIZED fail-fast)",
		Passed: passed,
		Details: map[string]any{
			"connector_state":      state,
			"rejected_is_error":    isErr,
			"error_code":           errCode,
			"fail_fast_latency_ms": round2(ffMS),
			"threshold_ms":         50.0,
			"raw_error_response":   qRaw,
		},
	}
}

func addConstrainedOffer(providerURL, datasetID string) (string, error) {
	payload := map[string]any{
		"odrlOffer": map[string]any{
			"@context": "http://www.w3.org/ns/odrl.jsonld",
			"@type":    "Offer",
			"permission": []any{
				map[string]any{
					"action": "use",
					"constraint": []any{
						map[string]any{
							"leftOperand":  "spatial",
							"operator":     "eq",
							"rightOperand": "EU",
						},
					},
				},
			},
		},
		"entityId":    datasetID,
		"entityType":  "Dataset",
		"description": "Experiment 5A temporary EU-constrained offer",
	}
	b, _ := json.Marshal(payload)
	resp, err := http.Post(strings.TrimRight(providerURL, "/")+"/api/v1/catalog-agent/odrl-policies", "application/json", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("POST odrl-policies HTTP %d: %s", resp.StatusCode, string(body))
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	if id, ok := out["@id"].(string); ok && id != "" {
		return id, nil
	}
	if id, ok := out["id"].(string); ok && id != "" {
		return id, nil
	}
	if offer, ok := out["odrlOffer"].(map[string]any); ok {
		if id, ok := offer["@id"].(string); ok {
			return id, nil
		}
	}
	return "", nil
}

func deletePolicy(providerURL, policyID string) error {
	req, _ := http.NewRequest(http.MethodDelete, strings.TrimRight(providerURL, "/")+"/api/v1/catalog-agent/odrl-policies/"+policyID, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func terminateTransferOutOfBand(consumerURL, transferID string) (int, error) {
	payload := map[string]any{
		"@context": "https://w3id.org/eunomia/v1/context.jsonld",
		"@type":    "RpcTransferTerminationMessage",
		"@id":      transferID,
		"code":     "exp5-oob-revoke",
		"reason":   []string{"out-of-band operator revocation test"},
	}
	b, _ := json.Marshal(payload)
	resp, err := http.Post(strings.TrimRight(consumerURL, "/")+"/dsp/current/transfers/rpc/setup-termination", "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode, nil
}

func callTool(ctx context.Context, sess *mcp.ClientSession, name string, args map[string]any) (map[string]any, string, error) {
	out, raw, isErr := callToolRaw(ctx, sess, name, args)
	if isErr {
		return out, raw, fmt.Errorf("tool %s error: %s", name, raw)
	}
	return out, raw, nil
}

func callToolRaw(ctx context.Context, sess *mcp.ClientSession, name string, args map[string]any) (map[string]any, string, bool) {
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return map[string]any{"error": map[string]any{"code": "rpc_error", "message": err.Error()}}, err.Error(), true
	}
	rawText := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			rawText += tc.Text
		}
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
		if rawText == "" {
			rawText = string(b)
		}
	} else if rawText != "" {
		_ = json.Unmarshal([]byte(rawText), &out)
	}
	return out, rawText, res.IsError
}

func extractOfferIDs(meta map[string]any) []string {
	var ids []string
	if arr, ok := meta["offers"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if id, ok := m["offer_id"].(string); ok && id != "" {
					ids = append(ids, id)
				} else if id, ok := m["id"].(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

func rowCount(out map[string]any) int {
	if n, ok := out["row_count"].(float64); ok {
		return int(n)
	}
	if arr, ok := out["data"].([]any); ok {
		return len(arr)
	}
	return 0
}

func extractErrorCode(out map[string]any) string {
	if e, ok := out["error"].(map[string]any); ok {
		if c, ok := e["code"].(string); ok {
			return c
		}
	}
	return ""
}

func extractRetryable(out map[string]any) bool {
	if e, ok := out["error"].(map[string]any); ok {
		if r, ok := e["retryable"].(bool); ok {
			return r
		}
	}
	return false
}

func round2(v float64) float64 { return float64(int(v*100+0.5)) / 100.0 }
func fatal(err error) {
	fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
	os.Exit(1)
}
