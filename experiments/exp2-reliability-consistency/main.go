// Command exp2 runs Experiment 2: N=100 deterministic reliability, response-payload consistency,
// upstream operation determinism, and dataplane token confinement verification against a live
// Eunomia ds-agent consumer/provider dataspace through mcp-dsagent.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"
)

type WorkloadSummary struct {
	Workload                   string  `json:"workload"`
	Tool                       string  `json:"tool"`
	Requests                   int     `json:"requests"`
	Succeeded                  int     `json:"succeeded"`
	Failed                     int     `json:"failed"`
	SuccessRatePct             float64 `json:"success_rate_pct"`
	DistinctPayloadHashes      int     `json:"distinct_payload_hashes"`
	PayloadConsistencyPct      float64 `json:"payload_consistency_pct"`
	AuditRowsRecorded          int     `json:"audit_rows_recorded"`
	DistinctUpstreamSequences  int     `json:"distinct_upstream_sequences"`
	UpstreamSequenceConsistent bool    `json:"upstream_sequence_consistent"`
	PrimaryUpstreamSequence    string  `json:"primary_upstream_sequence"`
	WarmUpstreamSequence       string  `json:"warm_upstream_sequence,omitempty"`
	MeanLatencyMS              float64 `json:"mean_latency_ms"`
	P50LatencyMS               float64 `json:"p50_latency_ms"`
	P95LatencyMS               float64 `json:"p95_latency_ms"`
	TokenLeaksInResponses      int     `json:"token_leaks_in_responses"`
}

type CycleSummary struct {
	Cycles               int     `json:"cycles"`
	Succeeded            int     `json:"succeeded"`
	Failed               int     `json:"failed"`
	SuccessRatePct       float64 `json:"success_rate_pct"`
	AgreementReusedCount int     `json:"agreement_reused_count"`
	MeanCycleDurationMS  float64 `json:"mean_cycle_duration_ms"`
	P50CycleDurationMS   float64 `json:"p50_cycle_duration_ms"`
	P95CycleDurationMS   float64 `json:"p95_cycle_duration_ms"`
	DistinctDataHashes   int     `json:"distinct_data_hashes"`
	DataConsistencyPct   float64 `json:"data_consistency_pct"`
}

type Summary struct {
	Experiment            string            `json:"experiment"`
	TimestampUTC          string            `json:"timestamp_utc"`
	MCPEndpoint           string            `json:"mcp_endpoint"`
	ConsumerURL           string            `json:"consumer_url"`
	ProviderAlias         string            `json:"provider_alias"`
	DatasetID             string            `json:"dataset_id"`
	N                     int               `json:"n_requests_per_workload"`
	CyclesN               int               `json:"stateful_cycles"`
	Workloads             []WorkloadSummary `json:"workloads"`
	StatefulCycles        CycleSummary      `json:"stateful_cycles_summary"`
	TotalAuditInvocations int               `json:"total_audit_invocations"`
	TotalAuditUpstream    int               `json:"total_audit_upstream_calls"`
	TokenLeaksInSQLiteDB  int               `json:"token_leaks_in_sqlite_db"`
	DataplaneTokenChecked bool              `json:"dataplane_token_checked"`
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
	endpoint := flag.String("endpoint", "http://127.0.0.1:28190/mcp", "mcp-dsagent Streamable HTTP endpoint")
	token := flag.String("token", "exp2-bench-token", "Bearer token for MCP HTTP endpoint")
	consumerURL := flag.String("consumer", "http://127.0.0.1:21100", "Consumer ds-agent URL (for token leak verification)")
	provider := flag.String("provider", "weather-provider", "Provider alias")
	datasetID := flag.String("dataset", "urn:dataset:madrid-daily-weather", "Dataset URN")
	n := flag.Int("n", 100, "Number of repeated requests per workload")
	cycles := flag.Int("cycles", 10, "Number of full stateful DSP cycles")
	dbPath := flag.String("db", "", "Path to mcp-dsagent SQLite audit database")
	outDir := flag.String("out", "results", "Output directory")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "exp2-reliability-client", Version: "1.0.0"}, nil)
	httpClient := &http.Client{
		Transport: bearerRT{base: http.DefaultTransport, token: *token},
		Timeout:   120 * time.Second,
	}
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   *endpoint,
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		fatal(fmt.Errorf("connect MCP: %w", err))
	}
	defer sess.Close()

	// Prepare CSV writer
	csvFile, err := os.Create(filepath.Join(*outDir, "reliability_runs.csv"))
	if err != nil {
		fatal(err)
	}
	defer csvFile.Close()
	cw := csv.NewWriter(csvFile)
	_ = cw.Write([]string{"workload", "iteration", "tool", "ok", "latency_ms", "payload_hash", "invocation_id", "error"})

	// Setup an active agreement + transfer for the N=100 data invocation workload
	fmt.Println("=== [Exp 2] Establishing initial contract and http+pull transfer ===")
	negOut, _, err := callTool(ctx, sess, "negotiate_access", map[string]any{
		"provider":   *provider,
		"dataset_id": *datasetID,
	})
	if err != nil {
		fatal(fmt.Errorf("initial negotiate_access: %w", err))
	}
	agrID, _ := negOut["agreement_id"].(string)
	if agrID == "" {
		fatal(fmt.Errorf("missing agreement_id in negotiate_access response: %v", negOut))
	}
	trOut, _, err := callTool(ctx, sess, "start_transfer", map[string]any{
		"provider":     *provider,
		"agreement_id": agrID,
	})
	if err != nil {
		fatal(fmt.Errorf("initial start_transfer: %w", err))
	}
	trID, _ := trOut["transfer_id"].(string)
	if trID == "" {
		fatal(fmt.Errorf("missing transfer_id in start_transfer response: %v", trOut))
	}
	fmt.Printf("Active agreement=%s transfer=%s\n", agrID, trID)

	// Fetch the actual pull token directly from consumer ds-agent so we can audit for zero leakage
	pullToken := fetchDataplaneToken(*consumerURL, trID)
	if pullToken != "" {
		fmt.Printf("Captured dataplane pull token (%d chars) for leak verification\n", len(pullToken))
	}

	var workloads []WorkloadSummary

	// Workload 1: N=100 list_datasets
	fmt.Printf("=== [Exp 2] Workload 1: %d x list_datasets ===\n", *n)
	w1 := runWorkload(ctx, sess, cw, "catalog_discovery", "list_datasets", map[string]any{
		"provider": *provider,
		"limit":    20,
	}, *n, pullToken)
	workloads = append(workloads, w1)

	// Workload 2: N=100 get_dataset_metadata
	fmt.Printf("=== [Exp 2] Workload 2: %d x get_dataset_metadata ===\n", *n)
	w2 := runWorkload(ctx, sess, cw, "metadata_retrieval", "get_dataset_metadata", map[string]any{
		"provider":   *provider,
		"dataset_id": *datasetID,
	}, *n, pullToken)
	workloads = append(workloads, w2)

	// Workload 3: N=100 query_data_service (over active transfer)
	fmt.Printf("=== [Exp 2] Workload 3: %d x query_data_service ===\n", *n)
	w3 := runWorkload(ctx, sess, cw, "data_service_invocation", "query_data_service", map[string]any{
		"transfer_id": trID,
		"params":      map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
	}, *n, pullToken)
	workloads = append(workloads, w3)

	// Stop initial transfer before running stateful cycles
	_, _, _ = callTool(ctx, sess, "stop_transfer", map[string]any{"transfer_id": trID})

	// Workload 4: N=10 full stateful DSP cycles (negotiate -> start_transfer -> query -> stop)
	fmt.Printf("=== [Exp 2] Workload 4: %d stateful DSP cycles (negotiate -> start_transfer -> query -> stop) ===\n", *cycles)
	cycSummary := runStatefulCycles(ctx, sess, cw, *provider, *datasetID, *cycles)

	cw.Flush()

	// Give async audit writer a moment to flush
	time.Sleep(1200 * time.Millisecond)

	// Audit SQLite DB consistency & token leak verification
	totalInv, totalUp, dbLeaks := 0, 0, 0
	if *dbPath != "" {
		db, err := sql.Open("sqlite", *dbPath)
		if err != nil {
			fatal(fmt.Errorf("open audit db: %w", err))
		}
		defer db.Close()

		_ = db.QueryRow(`SELECT COUNT(*) FROM invocations`).Scan(&totalInv)
		_ = db.QueryRow(`SELECT COUNT(*) FROM upstream_calls`).Scan(&totalUp)

		for i := range workloads {
			enrichAuditConsistency(db, &workloads[i])
		}

		if pullToken != "" {
			dbLeaks = scanSQLiteForToken(db, pullToken)
		}
	}

	sum := Summary{
		Experiment:            "exp2-reliability-consistency",
		TimestampUTC:          time.Now().UTC().Format(time.RFC3339),
		MCPEndpoint:           *endpoint,
		ConsumerURL:           *consumerURL,
		ProviderAlias:         *provider,
		DatasetID:             *datasetID,
		N:                     *n,
		CyclesN:               *cycles,
		Workloads:             workloads,
		StatefulCycles:        cycSummary,
		TotalAuditInvocations: totalInv,
		TotalAuditUpstream:    totalUp,
		TokenLeaksInSQLiteDB:  dbLeaks,
		DataplaneTokenChecked: pullToken != "",
	}

	b, _ := json.MarshalIndent(sum, "", "  ")
	if err := os.WriteFile(filepath.Join(*outDir, "reliability_summary.json"), b, 0o644); err != nil {
		fatal(err)
	}
	fmt.Println("=== [Exp 2] Summary ===")
	fmt.Println(string(b))
}

func runWorkload(ctx context.Context, sess *mcp.ClientSession, cw *csv.Writer, name, tool string, args map[string]any, n int, secretToken string) WorkloadSummary {
	ws := WorkloadSummary{Workload: name, Tool: tool, Requests: n}
	hashCounts := map[string]int{}
	var latencies []float64

	for i := 1; i <= n; i++ {
		t0 := time.Now()
		out, rawText, err := callTool(ctx, sess, tool, args)
		durMS := float64(time.Since(t0).Microseconds()) / 1000.0
		latencies = append(latencies, durMS)

		invID := extractInvID(out)
		if secretToken != "" && strings.Contains(rawText, secretToken) {
			ws.TokenLeaksInResponses++
		}

		if err != nil {
			ws.Failed++
			_ = cw.Write([]string{name, strconv.Itoa(i), tool, "false", fmt.Sprintf("%.3f", durMS), "", invID, err.Error()})
			continue
		}
		ws.Succeeded++
		h := canonicalHash(out)
		hashCounts[h]++
		_ = cw.Write([]string{name, strconv.Itoa(i), tool, "true", fmt.Sprintf("%.3f", durMS), h, invID, ""})
	}

	ws.SuccessRatePct = round2(100.0 * float64(ws.Succeeded) / float64(n))
	ws.DistinctPayloadHashes = len(hashCounts)
	maxCount := 0
	for _, c := range hashCounts {
		if c > maxCount {
			maxCount = c
		}
	}
	if ws.Succeeded > 0 {
		ws.PayloadConsistencyPct = round2(100.0 * float64(maxCount) / float64(ws.Succeeded))
	}
	ws.MeanLatencyMS, ws.P50LatencyMS, ws.P95LatencyMS = stats(latencies)
	return ws
}

func runStatefulCycles(ctx context.Context, sess *mcp.ClientSession, cw *csv.Writer, provider, datasetID string, cycles int) CycleSummary {
	cs := CycleSummary{Cycles: cycles}
	hashCounts := map[string]int{}
	var durations []float64

	for i := 1; i <= cycles; i++ {
		t0 := time.Now()
		neg, _, err := callTool(ctx, sess, "negotiate_access", map[string]any{
			"provider":   provider,
			"dataset_id": datasetID,
		})
		if err != nil {
			cs.Failed++
			_ = cw.Write([]string{"stateful_cycle", strconv.Itoa(i), "cycle", "false", fmt.Sprintf("%.3f", msSince(t0)), "", "", err.Error()})
			continue
		}
		if reused, ok := neg["reused"].(bool); ok && reused {
			cs.AgreementReusedCount++
		}
		agrID, _ := neg["agreement_id"].(string)

		tr, _, err := callTool(ctx, sess, "start_transfer", map[string]any{
			"provider":     provider,
			"agreement_id": agrID,
		})
		if err != nil {
			cs.Failed++
			_ = cw.Write([]string{"stateful_cycle", strconv.Itoa(i), "cycle", "false", fmt.Sprintf("%.3f", msSince(t0)), "", "", err.Error()})
			continue
		}
		trID, _ := tr["transfer_id"].(string)

		qOut, _, err := callTool(ctx, sess, "query_data_service", map[string]any{
			"transfer_id": trID,
			"params":      map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
		})
		if err != nil {
			_, _, _ = callTool(ctx, sess, "stop_transfer", map[string]any{"transfer_id": trID})
			cs.Failed++
			_ = cw.Write([]string{"stateful_cycle", strconv.Itoa(i), "cycle", "false", fmt.Sprintf("%.3f", msSince(t0)), "", "", err.Error()})
			continue
		}

		_, _, err = callTool(ctx, sess, "stop_transfer", map[string]any{"transfer_id": trID})
		dur := msSince(t0)
		durations = append(durations, dur)
		if err != nil {
			cs.Failed++
			_ = cw.Write([]string{"stateful_cycle", strconv.Itoa(i), "cycle", "false", fmt.Sprintf("%.3f", dur), "", "", err.Error()})
			continue
		}
		cs.Succeeded++
		h := canonicalHash(qOut)
		hashCounts[h]++
		_ = cw.Write([]string{"stateful_cycle", strconv.Itoa(i), "cycle", "true", fmt.Sprintf("%.3f", dur), h, "", ""})
	}

	cs.SuccessRatePct = round2(100.0 * float64(cs.Succeeded) / float64(cycles))
	cs.DistinctDataHashes = len(hashCounts)
	maxC := 0
	for _, c := range hashCounts {
		if c > maxC {
			maxC = c
		}
	}
	if cs.Succeeded > 0 {
		cs.DataConsistencyPct = round2(100.0 * float64(maxC) / float64(cs.Succeeded))
	}
	cs.MeanCycleDurationMS, cs.P50CycleDurationMS, cs.P95CycleDurationMS = stats(durations)
	return cs
}

func enrichAuditConsistency(db *sql.DB, ws *WorkloadSummary) {
	rows, err := db.Query(`SELECT id FROM invocations WHERE tool = ? AND status = 'ok' ORDER BY started_at ASC`, ws.Tool)
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	// Take the first ws.Succeeded rows belonging to this workload (query_data_service also runs during cycles later)
	if len(ids) > ws.Succeeded {
		ids = ids[:ws.Succeeded]
	}
	ws.AuditRowsRecorded = len(ids)
	seqCounts := map[string]int{}
	for _, id := range ids {
		urows, err := db.Query(`SELECT method, route, status_code FROM upstream_calls WHERE invocation_id = ? ORDER BY id ASC`, id)
		if err != nil {
			continue
		}
		var parts []string
		for urows.Next() {
			var m, r string
			var sc int
			if urows.Scan(&m, &r, &sc) == nil {
				parts = append(parts, fmt.Sprintf("%s %s [%d]", m, r, sc))
			}
		}
		urows.Close()
		seq := strings.Join(parts, " -> ")
		seqCounts[seq]++
	}
	ws.DistinctUpstreamSequences = len(seqCounts)
	// Find most frequent sequence (steady-state) and any cold-first sequence
	type kv struct {
		k string
		v int
	}
	var list []kv
	for k, v := range seqCounts {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	if len(list) > 0 {
		ws.PrimaryUpstreamSequence = fmt.Sprintf("%s (x%d)", list[0].k, list[0].v)
	}
	if len(list) > 1 {
		ws.WarmUpstreamSequence = fmt.Sprintf("%s (x%d)", list[1].k, list[1].v)
	}
	// Consistent if 1 sequence, or (for query_data_service) 1 cold dataplane-lookup + 99 steady-state proxy fetches
	ws.UpstreamSequenceConsistent = (len(list) == 1) || (ws.Tool == "query_data_service" && len(list) == 2 && list[0].v == ws.Succeeded-1)
}

func fetchDataplaneToken(consumerURL, transferID string) string {
	resp, err := http.Get(strings.TrimRight(consumerURL, "/") + "/api/v1/transfer-agent/dataplane/dataplane-processes/transfer-process/" + transferID)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var dp struct {
		IngressConfig struct {
			HTTPListener struct {
				Token string `json:"token"`
			} `json:"HttpListener"`
		} `json:"ingressConfig"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&dp); err != nil {
		return ""
	}
	return dp.IngressConfig.HTTPListener.Token
}

func scanSQLiteForToken(db *sql.DB, token string) int {
	leaks := 0
	like := "%" + token + "%"
	queries := []string{
		`SELECT COUNT(*) FROM invocations WHERE args_json LIKE ? OR result_summary LIKE ? OR error_message LIKE ?`,
		`SELECT COUNT(*) FROM upstream_calls WHERE route LIKE ? OR error LIKE ?`,
		`SELECT COUNT(*) FROM operations WHERE key LIKE ? OR state LIKE ?`,
	}
	for i, q := range queries {
		var c int
		var err error
		if i == 0 {
			err = db.QueryRow(q, like, like, like).Scan(&c)
		} else {
			err = db.QueryRow(q, like, like).Scan(&c)
		}
		if err == nil {
			leaks += c
		}
	}
	return leaks
}

func callTool(ctx context.Context, sess *mcp.ClientSession, name string, args map[string]any) (map[string]any, string, error) {
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, "", err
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
	if res.IsError {
		return out, rawText, fmt.Errorf("tool %s returned error: %s", name, rawText)
	}
	return out, rawText, nil
}

func extractInvID(out map[string]any) string {
	if meta, ok := out["meta"].(map[string]any); ok {
		if id, ok := meta["invocation_id"].(string); ok {
			return id
		}
	}
	return ""
}

func canonicalHash(out map[string]any) string {
	// Deep copy and strip volatile per-request fields (meta.invocation_id, transfer_id if dynamic)
	b, _ := json.Marshal(out)
	var cp map[string]any
	_ = json.Unmarshal(b, &cp)
	if meta, ok := cp["meta"].(map[string]any); ok {
		delete(meta, "invocation_id")
	}
	// For query_data_service across cycles, transfer_id changes per cycle while returned data is identical
	delete(cp, "transfer_id")
	canon, _ := json.Marshal(cp)
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:8])
}

func msSince(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000.0 }

func stats(vals []float64) (mean, p50, p95 float64) {
	if len(vals) == 0 {
		return 0, 0, 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	sum := 0.0
	for _, v := range cp {
		sum += v
	}
	mean = round2(sum / float64(len(cp)))
	p50 = round2(cp[int(float64(len(cp)-1)*0.50)])
	p95 = round2(cp[int(float64(len(cp)-1)*0.95)])
	return
}

func round2(v float64) float64 { return float64(int(v*100+0.5)) / 100.0 }

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
	os.Exit(1)
}
