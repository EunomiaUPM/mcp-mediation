// Command exp3 runs Experiment 3: Paired performance overhead benchmark comparing direct
// consumer ds-agent HTTP access (no mediation) against mcp-dsagent over stdio and Streamable HTTP
// (Bearer auth), plus cold vs. warm stateful DSP orchestration latency and upstream amplification.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"
)

const eunomiaContext = "https://w3id.org/eunomia/v1/context.jsonld"

type OpStats struct {
	Environment        string  `json:"environment"`
	Operation          string  `json:"operation"`
	Mode               string  `json:"mode"` // direct_http | mcp_stdio | mcp_http
	N                  int     `json:"n"`
	Succeeded          int     `json:"succeeded"`
	Failed             int     `json:"failed"`
	MeanMS             float64 `json:"mean_ms"`
	P50MS              float64 `json:"p50_ms"`
	P95MS              float64 `json:"p95_ms"`
	P99MS              float64 `json:"p99_ms"`
	MinMS              float64 `json:"min_ms"`
	MaxMS              float64 `json:"max_ms"`
	ThroughputRPS      float64 `json:"throughput_rps"`
	PairedOverheadP50  float64 `json:"paired_overhead_p50_ms,omitempty"`
	PairedOverheadMean float64 `json:"paired_overhead_mean_ms,omitempty"`
	AuditSelfP50MS     float64 `json:"audit_mediator_self_p50_ms,omitempty"`
	AuditSelfP95MS     float64 `json:"audit_mediator_self_p95_ms,omitempty"`
	UpstreamCallsAvg   float64 `json:"upstream_calls_avg,omitempty"`
}

type StatefulStageStats struct {
	Stage             string  `json:"stage"`
	Runs              int     `json:"runs"`
	MeanMS            float64 `json:"mean_ms"`
	P50MS             float64 `json:"p50_ms"`
	P95MS             float64 `json:"p95_ms"`
	UpstreamCallsMean float64 `json:"upstream_calls_mean"`
}

type EnvReport struct {
	Environment   string               `json:"environment"`
	ConsumerURL   string               `json:"consumer_url"`
	ProviderAlias string               `json:"provider_alias"`
	ProviderDID   string               `json:"provider_did"`
	DatasetID     string               `json:"dataset_id"`
	Warmup        int                  `json:"warmup"`
	N             int                  `json:"n"`
	Operations    []OpStats            `json:"operations"`
	StatefulReuse []StatefulStageStats `json:"stateful_reuse,omitempty"`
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
	envName := flag.String("env", "real-dataspace", "Environment label (real-dataspace | fake-dsagent)")
	consumerURL := flag.String("consumer", "http://127.0.0.1:21100", "Consumer ds-agent base URL")
	providerURL := flag.String("provider-url", "http://127.0.0.1:21200", "Provider base URL (optional for fake)")
	providerAlias := flag.String("provider", "weather-provider", "Provider alias")
	providerDIDFlag := flag.String("provider-did", "", "Explicit provider DID (optional; auto-detected)")
	datasetID := flag.String("dataset", "urn:dataset:madrid-daily-weather", "Dataset URN")
	mcpBin := flag.String("mcp-bin", "./bin/mcp-dsagent", "Path to mcp-dsagent binary")
	httpEndpoint := flag.String("http-endpoint", "http://127.0.0.1:28290/mcp", "Running mcp-dsagent Streamable HTTP endpoint")
	httpToken := flag.String("http-token", "exp3-bench-token", "Bearer token for Streamable HTTP endpoint")
	httpDB := flag.String("http-db", "", "Path to HTTP mcp-dsagent SQLite audit DB")
	warmup := flag.Int("warmup", 10, "Warmup iterations per operation/mode")
	n := flag.Int("n", 100, "Measured iterations per operation/mode")
	runStateful := flag.Bool("stateful", true, "Run cold vs. warm stateful orchestration benchmark")
	outFile := flag.String("out-json", "results/env.json", "Output JSON path")
	csvFile := flag.String("out-csv", "results/raw.csv", "Output raw CSV path")
	flag.Parse()

	if err := os.MkdirAll(filepath.Dir(*outFile), 0o755); err != nil {
		fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// Connect to Streamable HTTP mcp-dsagent first to establish transfer and read provider DID
	httpMCPClient := mcp.NewClient(&mcp.Implementation{Name: "exp3-http-bench", Version: "1.0.0"}, nil)
	httpSess, err := httpMCPClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: *httpEndpoint,
		HTTPClient: &http.Client{
			Transport: bearerRT{base: http.DefaultTransport, token: *httpToken},
			Timeout:   120 * time.Second,
		},
	}, nil)
	if err != nil {
		fatal(fmt.Errorf("connect HTTP MCP: %w", err))
	}
	defer httpSess.Close()

	// Resolve provider DID via list_providers
	provDID := *providerDIDFlag
	if provDID == "" {
		pOut, err := callTool(ctx, httpSess, "list_providers", map[string]any{})
		if err != nil {
			fatal(fmt.Errorf("list_providers: %w", err))
		}
		if arr, ok := pOut["providers"].([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					if m["alias"] == *providerAlias || len(arr) == 1 {
						provDID, _ = m["did"].(string)
						break
					}
				}
			}
		}
	}
	if provDID == "" {
		fatal(fmt.Errorf("could not resolve provider DID for alias %s", *providerAlias))
	}

	// Ensure we have an active agreement & STARTED transfer for the paired dataplane benchmark
	negOut, err := callTool(ctx, httpSess, "negotiate_access", map[string]any{
		"provider":   *providerAlias,
		"dataset_id": *datasetID,
	})
	if err != nil {
		fatal(fmt.Errorf("setup negotiate_access: %w", err))
	}
	agrID, _ := negOut["agreement_id"].(string)
	trOut, err := callTool(ctx, httpSess, "start_transfer", map[string]any{
		"provider":     *providerAlias,
		"agreement_id": agrID,
	})
	if err != nil {
		fatal(fmt.Errorf("setup start_transfer: %w", err))
	}
	transferID, _ := trOut["transfer_id"].(string)

	// Fetch dataplane ingress URL and pull token directly from consumer ds-agent for the direct baseline
	dpURL, dpToken, err := fetchDataplaneDirect(*consumerURL, transferID)
	if err != nil {
		fatal(fmt.Errorf("fetch direct dataplane access: %w", err))
	}
	fmt.Printf("[%s] providerDID=%s... transfer=%s dpURL=%s\n", *envName, shortStr(provDID, 24), transferID, dpURL)

	// Start stdio mcp-dsagent process with isolated SQLite audit DB
	stdioDB := filepath.Join(filepath.Dir(*outFile), fmt.Sprintf("tmp-stdio-%s.db", *envName))
	_ = os.Remove(stdioDB)
	defer func() {
		_ = os.Remove(stdioDB)
		_ = os.Remove(stdioDB + "-shm")
		_ = os.Remove(stdioDB + "-wal")
	}()

	peersJSON := fmt.Sprintf(`[{"alias":%q,"url":%q,"did":%q}]`, *providerAlias, *providerURL, provDID)
	stdioCmd := exec.CommandContext(ctx, *mcpBin, "serve", "--transport", "stdio")
	stdioCmd.Env = append(os.Environ(),
		"MCPDS_CONNECTOR_BASE_URL="+*consumerURL,
		"MCPDS_CONNECTOR_AUTH_MODE=none",
		"MCPDS_CONNECTOR_PEERS="+peersJSON,
		"MCPDS_CATALOG_CACHE_TTL=0s",
		"MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS=1000",
		"MCPDS_TOOLS_RATE_LIMIT_BURST=1000",
		"MCPDS_ADMIN_ENABLED=false",
		"MCPDS_TELEMETRY_LOG_LEVEL=error",
		"MCPDS_STORE_DSN=file:"+stdioDB+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
	)
	stdioClient := mcp.NewClient(&mcp.Implementation{Name: "exp3-stdio-bench", Version: "1.0.0"}, nil)
	stdioSess, err := stdioClient.Connect(ctx, &mcp.CommandTransport{Command: stdioCmd}, nil)
	if err != nil {
		fatal(fmt.Errorf("connect stdio MCP: %w", err))
	}
	defer stdioSess.Close()

	// Prepare CSV writer
	cf, err := os.Create(*csvFile)
	if err != nil {
		fatal(err)
	}
	defer cf.Close()
	cw := csv.NewWriter(cf)
	_ = cw.Write([]string{"environment", "operation", "mode", "iteration", "ok", "latency_ms"})

	directClient := &http.Client{Timeout: 60 * time.Second}
	queryParams := map[string]any{"from": "2026-08-01", "to": "2026-08-14"}
	dpQueryURL := dpURL + "?from=2026-08-01&to=2026-08-14"

	type opSpec struct {
		name     string
		tool     string
		toolArgs map[string]any
		directFn func() error
	}
	ops := []opSpec{
		{
			name:     "catalog_discovery",
			tool:     "list_datasets",
			toolArgs: map[string]any{"provider": *providerAlias, "limit": 20, "no_cache": true},
			directFn: func() error {
				return postJSON(directClient, strings.TrimRight(*consumerURL, "/")+"/dsp/current/catalog/rpc/setup-catalog-request", map[string]any{
					"@context":            eunomiaContext,
					"@type":               "RpcCatalogRequestMessage",
					"associatedAgentPeer": provDID,
					"noCache":             true,
				})
			},
		},
		{
			name:     "metadata_retrieval",
			tool:     "get_dataset_metadata",
			toolArgs: map[string]any{"provider": *providerAlias, "dataset_id": *datasetID},
			directFn: func() error {
				return postJSON(directClient, strings.TrimRight(*consumerURL, "/")+"/dsp/current/catalog/rpc/setup-dataset-request", map[string]any{
					"@context":            eunomiaContext,
					"@type":               "RpcDatasetRequestMessage",
					"associatedAgentPeer": provDID,
					"dataset":             *datasetID,
				})
			},
		},
		{
			name:     "dataplane_query",
			tool:     "query_data_service",
			toolArgs: map[string]any{"transfer_id": transferID, "params": queryParams},
			directFn: func() error {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, dpQueryURL, nil)
				if dpToken != "" {
					req.Header.Set("Authorization", "Bearer "+dpToken)
				}
				resp, err := directClient.Do(req)
				if err != nil {
					return err
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != 200 {
					return fmt.Errorf("direct dataplane HTTP %d", resp.StatusCode)
				}
				return nil
			},
		},
	}

	var allStats []OpStats
	directBaselines := map[string]OpStats{}

	// Run each operation across direct_http, mcp_stdio, mcp_http
	for _, op := range ops {
		fmt.Printf("[%s] Benchmarking %-20s direct_http ...\n", *envName, op.name)
		stDirect := benchLoop(*envName, op.name, "direct_http", *warmup, *n, cw, op.directFn)
		directBaselines[op.name] = stDirect
		allStats = append(allStats, stDirect)

		fmt.Printf("[%s] Benchmarking %-20s mcp_stdio ...\n", *envName, op.name)
		tStdioStart := time.Now().UTC()
		stStdio := benchLoop(*envName, op.name, "mcp_stdio", *warmup, *n, cw, func() error {
			_, err := callTool(ctx, stdioSess, op.tool, op.toolArgs)
			return err
		})
		stStdio.PairedOverheadP50 = round3(stStdio.P50MS - stDirect.P50MS)
		stStdio.PairedOverheadMean = round3(stStdio.MeanMS - stDirect.MeanMS)
		time.Sleep(400 * time.Millisecond)
		enrichSelfOverhead(stdioDB, op.tool, tStdioStart, &stStdio)
		allStats = append(allStats, stStdio)

		fmt.Printf("[%s] Benchmarking %-20s mcp_http ...\n", *envName, op.name)
		tHTTPStart := time.Now().UTC()
		stHTTP := benchLoop(*envName, op.name, "mcp_http", *warmup, *n, cw, func() error {
			_, err := callTool(ctx, httpSess, op.tool, op.toolArgs)
			return err
		})
		stHTTP.PairedOverheadP50 = round3(stHTTP.P50MS - stDirect.P50MS)
		stHTTP.PairedOverheadMean = round3(stHTTP.MeanMS - stDirect.MeanMS)
		if *httpDB != "" {
			time.Sleep(400 * time.Millisecond)
			enrichSelfOverhead(*httpDB, op.tool, tHTTPStart, &stHTTP)
		}
		allStats = append(allStats, stHTTP)
	}

	// Stop the transfer used for paired benchmark
	_, _ = callTool(ctx, httpSess, "stop_transfer", map[string]any{"transfer_id": transferID})

	// Cold vs. warm stateful orchestration stages (only when requested)
	var statefulStages []StatefulStageStats
	if *runStateful {
		fmt.Printf("[%s] Benchmarking stateful DSP reuse stages (cold contract+transfer vs. warm transfer vs. hot read)...\n", *envName)
		statefulStages = benchStatefulStages(ctx, *envName, *mcpBin, *consumerURL, *providerURL, provDID, *providerAlias, *datasetID, filepath.Dir(*outFile))
	}

	cw.Flush()

	rep := EnvReport{
		Environment:   *envName,
		ConsumerURL:   *consumerURL,
		ProviderAlias: *providerAlias,
		ProviderDID:   provDID,
		DatasetID:     *datasetID,
		Warmup:        *warmup,
		N:             *n,
		Operations:    allStats,
		StatefulReuse: statefulStages,
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(*outFile, b, 0o644); err != nil {
		fatal(err)
	}
	fmt.Println(string(b))
}

func benchLoop(env, op, mode string, warmup, n int, cw *csv.Writer, fn func() error) OpStats {
	for i := 0; i < warmup; i++ {
		_ = fn()
	}
	var lats []float64
	okCount, failCount := 0, 0
	tBurst := time.Now()
	for i := 1; i <= n; i++ {
		t0 := time.Now()
		err := fn()
		ms := float64(time.Since(t0).Microseconds()) / 1000.0
		if err != nil {
			failCount++
			_ = cw.Write([]string{env, op, mode, strconv.Itoa(i), "false", fmt.Sprintf("%.3f", ms)})
			continue
		}
		okCount++
		lats = append(lats, ms)
		_ = cw.Write([]string{env, op, mode, strconv.Itoa(i), "true", fmt.Sprintf("%.3f", ms)})
	}
	burstSec := time.Since(tBurst).Seconds()
	rps := 0.0
	if burstSec > 0 {
		rps = round2(float64(okCount) / burstSec)
	}
	mean, p50, p95, p99, minV, maxV := fullStats(lats)
	return OpStats{
		Environment:   env,
		Operation:     op,
		Mode:          mode,
		N:             n,
		Succeeded:     okCount,
		Failed:        failCount,
		MeanMS:        mean,
		P50MS:         p50,
		P95MS:         p95,
		P99MS:         p99,
		MinMS:         minV,
		MaxMS:         maxV,
		ThroughputRPS: rps,
	}
}

func benchStatefulStages(ctx context.Context, envName, mcpBin, consumerURL, providerURL, provDID, providerAlias, datasetID, dir string) []StatefulStageStats {
	const runs = 5
	var coldMS, warmAgrMS, hotReadMS []float64
	var coldUp, warmAgrUp, hotReadUp []float64

	peersJSON := fmt.Sprintf(`[{"alias":%q,"url":%q,"did":%q}]`, providerAlias, providerURL, provDID)

	for i := 0; i < runs; i++ {
		db := filepath.Join(dir, fmt.Sprintf("tmp-stateful-%s-%d.db", envName, i))
		_ = os.Remove(db)
		cmd := exec.CommandContext(ctx, mcpBin, "serve", "--transport", "stdio")
		cmd.Env = append(os.Environ(),
			"MCPDS_CONNECTOR_BASE_URL="+consumerURL,
			"MCPDS_CONNECTOR_AUTH_MODE=none",
			"MCPDS_CONNECTOR_PEERS="+peersJSON,
			"MCPDS_CATALOG_CACHE_TTL=0s",
			"MCPDS_TOOLS_RATE_LIMIT_GLOBAL_RPS=500",
			"MCPDS_TOOLS_RATE_LIMIT_BURST=500",
			"MCPDS_ADMIN_ENABLED=false",
			"MCPDS_TELEMETRY_LOG_LEVEL=error",
			"MCPDS_STORE_DSN=file:"+db+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)",
		)
		cli := mcp.NewClient(&mcp.Implementation{Name: "exp3-stateful", Version: "1.0.0"}, nil)
		sess, err := cli.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			continue
		}

		// Stage A: Cold explicit DSP negotiation + transfer + query (fresh mediation store)
		tCold := time.Now()
		neg, err1 := callTool(ctx, sess, "negotiate_access", map[string]any{"provider": providerAlias, "dataset_id": datasetID})
		agrID, _ := neg["agreement_id"].(string)
		tr, err2 := callTool(ctx, sess, "start_transfer", map[string]any{"provider": providerAlias, "agreement_id": agrID})
		trID, _ := tr["transfer_id"].(string)
		_, err3 := callTool(ctx, sess, "query_data_service", map[string]any{"transfer_id": trID, "params": map[string]any{"from": "2026-08-01", "to": "2026-08-14"}})
		if err1 == nil && err2 == nil && err3 == nil {
			coldMS = append(coldMS, float64(time.Since(tCold).Microseconds())/1000.0)
		}

		// Stage C: Hot composite query_data_service reusing active agreement & STARTED transfer
		tHot := time.Now()
		_, errHot := callTool(ctx, sess, "query_data_service", map[string]any{
			"provider":   providerAlias,
			"dataset_id": datasetID,
			"params":     map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
		})
		if errHot == nil {
			hotReadMS = append(hotReadMS, float64(time.Since(tHot).Microseconds())/1000.0)
		}

		// Close transfer, then measure Stage B: Warm composite query_data_service (reuses agreement, starts new transfer, reads)
		_, _ = callTool(ctx, sess, "stop_transfer", map[string]any{"transfer_id": trID})
		tWarm := time.Now()
		wOut, errWarm := callTool(ctx, sess, "query_data_service", map[string]any{
			"provider":   providerAlias,
			"dataset_id": datasetID,
			"params":     map[string]any{"from": "2026-08-01", "to": "2026-08-14"},
		})
		if errWarm == nil {
			warmAgrMS = append(warmAgrMS, float64(time.Since(tWarm).Microseconds())/1000.0)
			if newTr, ok := wOut["transfer_id"].(string); ok && newTr != "" {
				_, _ = callTool(ctx, sess, "stop_transfer", map[string]any{"transfer_id": newTr})
			}
		}

		time.Sleep(400 * time.Millisecond)
		sess.Close()

		// Read upstream call counts from SQLite
		if sqldb, err := sql.Open("sqlite", db); err == nil {
			rows, err := sqldb.Query(`SELECT tool, upstream_count FROM invocations WHERE status='ok' ORDER BY started_at ASC`)
			if err == nil {
				var counts []int
				var tools []string
				for rows.Next() {
					var tl string
					var c int
					if rows.Scan(&tl, &c) == nil {
						tools = append(tools, tl)
						counts = append(counts, c)
					}
				}
				rows.Close()
				// First 3 invocations = negotiate + start_transfer + query (Stage A)
				// 4th = hot composite query (Stage C)
				// 5th = stop_transfer, 6th = warm composite query (Stage B)
				if len(counts) >= 6 {
					coldUp = append(coldUp, float64(counts[0]+counts[1]+counts[2]))
					hotReadUp = append(hotReadUp, float64(counts[3]))
					warmAgrUp = append(warmAgrUp, float64(counts[5]))
				}
			}
			sqldb.Close()
		}
		_ = os.Remove(db)
		_ = os.Remove(db + "-shm")
		_ = os.Remove(db + "-wal")
	}

	mk := func(name string, lats, ups []float64) StatefulStageStats {
		mean, p50, p95, _, _, _ := fullStats(lats)
		upMean, _, _, _, _, _ := fullStats(ups)
		return StatefulStageStats{
			Stage:             name,
			Runs:              len(lats),
			MeanMS:            mean,
			P50MS:             p50,
			P95MS:             p95,
			UpstreamCallsMean: round2(upMean),
		}
	}
	return []StatefulStageStats{
		mk("cold_negotiate_transfer_read", coldMS, coldUp),
		mk("warm_agreement_new_transfer_read", warmAgrMS, warmAgrUp),
		mk("hot_transfer_reused_read", hotReadMS, hotReadUp),
	}
}

func enrichSelfOverhead(dbPath, tool string, since time.Time, st *OpStats) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return
	}
	defer db.Close()
	rows, err := db.Query(`
		SELECT i.duration_ms, COALESCE(SUM(u.duration_ms), 0), COUNT(u.id)
		FROM invocations i
		LEFT JOIN upstream_calls u ON u.invocation_id = i.id
		WHERE i.tool = ? AND i.status = 'ok' AND i.started_at >= ?
		GROUP BY i.id
		ORDER BY i.started_at ASC
	`, tool, since.Format(time.RFC3339))
	if err != nil {
		return
	}
	defer rows.Close()
	var selfVals []float64
	var upCounts []float64
	for rows.Next() {
		var dur, upDur, upCnt int
		if rows.Scan(&dur, &upDur, &upCnt) == nil {
			diff := float64(dur - upDur)
			if diff < 0 {
				diff = 0
			}
			selfVals = append(selfVals, diff)
			upCounts = append(upCounts, float64(upCnt))
		}
	}
	if len(selfVals) > st.N {
		selfVals = selfVals[len(selfVals)-st.N:]
		upCounts = upCounts[len(upCounts)-st.N:]
	}
	if len(selfVals) > 0 {
		_, p50, p95, _, _, _ := fullStats(selfVals)
		upMean, _, _, _, _, _ := fullStats(upCounts)
		st.AuditSelfP50MS = p50
		st.AuditSelfP95MS = p95
		st.UpstreamCallsAvg = round2(upMean)
	}
}

func fetchDataplaneDirect(consumerURL, transferID string) (string, string, error) {
	base := strings.TrimRight(consumerURL, "/")
	resp, err := http.Get(base + "/api/v1/transfer-agent/dataplane/dataplane-processes/transfer-process/" + transferID)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var dp struct {
		ID            string `json:"id"`
		IngressConfig struct {
			HTTPListener struct {
				Token string `json:"token"`
			} `json:"HttpListener"`
		} `json:"ingressConfig"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&dp); err != nil {
		return "", "", err
	}
	return base + "/dataplane/proxy/" + dp.ID, dp.IngressConfig.HTTPListener.Token, nil
}

func postJSON(cli *http.Client, target string, payload any) error {
	b, _ := json.Marshal(payload)
	resp, err := cli.Post(target, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, target)
	}
	return nil
}

func callTool(ctx context.Context, sess *mcp.ClientSession, name string, args map[string]any) (map[string]any, error) {
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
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
	} else if rawText != "" {
		_ = json.Unmarshal([]byte(rawText), &out)
	}
	if res.IsError {
		return out, fmt.Errorf("tool %s error: %s", name, rawText)
	}
	return out, nil
}

func fullStats(vals []float64) (mean, p50, p95, p99, minV, maxV float64) {
	if len(vals) == 0 {
		return
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	sum := 0.0
	for _, v := range cp {
		sum += v
	}
	pct := func(p float64) float64 {
		idx := int(float64(len(cp)-1) * p)
		return round3(cp[idx])
	}
	return round3(sum / float64(len(cp))), pct(0.50), pct(0.95), pct(0.99), round3(cp[0]), round3(cp[len(cp)-1])
}

func round2(v float64) float64 { return float64(int(v*100+0.5)) / 100.0 }
func round3(v float64) float64 {
	if v < 0 {
		return -float64(int(-v*1000+0.5)) / 1000.0
	}
	return float64(int(v*1000+0.5)) / 1000.0
}
func shortStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
func fatal(err error) {
	fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
	os.Exit(1)
}
