// Package eval runs a deterministic tool sequence against the server, as in the paper's evaluation (§VI).
package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

type Options struct {
	Command     []string // server command for stdio; empty uses Endpoint
	Endpoint    string   // Streamable HTTP URL
	Token       string   // bearer for the HTTP endpoint
	Provider    string
	DatasetID   string
	Query       string
	Path        string
	Params      map[string]string
	Autopilot   string // provider base URL to auto-approve negotiations, "" disables it
	Consumer    string // consumer ds-agent URL, where the autopilot finds the MCP's own negotiations
	WaitSeconds int
	Out         io.Writer
}

type StepResult struct {
	Step       string         `json:"step"`
	Tool       string         `json:"tool"`
	OK         bool           `json:"ok"`
	DurationMS int64          `json:"duration_ms"`
	Error      string         `json:"error,omitempty"`
	Result     map[string]any `json:"result,omitempty"`
}

type Report struct {
	Started  time.Time    `json:"started"`
	Tools    []string     `json:"tools"`
	Steps    []StepResult `json:"steps"`
	Passed   bool         `json:"passed"`
	Duration string       `json:"duration"`
}

func Command(version string) *cobra.Command {
	var o Options
	var params []string
	cmd := &cobra.Command{Use: "eval", Short: "Run the deterministic evaluation sequence (paper §VI)",
		RunE: func(c *cobra.Command, args []string) error {
			o.Out = c.OutOrStdout()
			o.Params = map[string]string{}
			for _, p := range params {
				k, v, _ := strings.Cut(p, "=")
				o.Params[k] = v
			}
			if o.Endpoint == "" && len(o.Command) == 0 {
				exe, _ := os.Executable()
				o.Command = []string{exe, "serve", "--transport", "stdio"}
				if f := c.Flag("config"); f != nil && f.Value.String() != "" {
					o.Command = append(o.Command, "--config", f.Value.String())
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			rep, err := Run(ctx, o)
			if err != nil {
				return err
			}
			if !rep.Passed {
				return fmt.Errorf("evaluation failed")
			}
			return nil
		}}
	f := cmd.Flags()
	f.StringVar(&o.Endpoint, "endpoint", "", "Streamable HTTP endpoint (default: spawn this binary over stdio)")
	f.StringVar(&o.Token, "token", os.Getenv("MCPDS_EVAL_TOKEN"), "bearer token for --endpoint")
	f.StringVar(&o.Provider, "provider", "", "provider alias or DID")
	f.StringVar(&o.DatasetID, "dataset", "", "dataset URN (default: first dataset with one http+pull distribution)")
	f.StringVar(&o.Query, "query", "", "free text for list_datasets")
	f.StringVar(&o.Path, "path", "", "path for query_data_service")
	f.StringArrayVar(&params, "param", nil, "key=value for query_data_service (repeatable)")
	f.StringVar(&o.Autopilot, "provider-autopilot", "", "provider ds-agent URL; approves our negotiations there (test only)")
	f.StringVar(&o.Consumer, "consumer-url", "http://127.0.0.1:1100", "consumer ds-agent URL the autopilot reads our negotiations from")
	f.IntVar(&o.WaitSeconds, "wait", 90, "wait_seconds for query_data_service")
	cmd.AddCommand(AutopilotCommand())
	return cmd
}

type bearer struct {
	rt    httpRoundTripper
	token string
}

func Run(ctx context.Context, o Options) (*Report, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-dsagent-eval", Version: "1"}, nil)
	var t mcp.Transport
	if o.Endpoint != "" {
		t = &mcp.StreamableClientTransport{Endpoint: o.Endpoint, HTTPClient: authClient(o.Token)}
	} else {
		cmd := exec.CommandContext(ctx, o.Command[0], o.Command[1:]...)
		cmd.Stderr = os.Stderr
		cmd.Env = append(os.Environ(), "MCPDS_ADMIN_ENABLED=false")
		t = &mcp.CommandTransport{Command: cmd}
	}
	sess, err := client.Connect(ctx, t, nil)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer sess.Close()

	if o.Autopilot != "" {
		ap := NewAutopilot(o.Autopilot, o.Consumer, "mcp", os.Stderr)
		go ap.Run(ctx)
	}

	rep := &Report{Started: time.Now(), Passed: true}
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, tl := range tools.Tools {
		rep.Tools = append(rep.Tools, tl.Name)
	}
	call := func(step, tool string, args map[string]any) map[string]any {
		start := time.Now()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		sr := StepResult{Step: step, Tool: tool, DurationMS: time.Since(start).Milliseconds()}
		var body map[string]any
		switch {
		case err != nil:
			sr.Error = err.Error()
		case res.IsError:
			for _, c := range res.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					sr.Error = tc.Text
				}
			}
		default:
			b, _ := json.Marshal(res.StructuredContent)
			_ = json.Unmarshal(b, &body)
			sr.OK = true
			sr.Result = compact(body)
		}
		rep.Passed = rep.Passed && sr.OK
		rep.Steps = append(rep.Steps, sr)
		fmt.Fprintf(os.Stderr, "[%s] %-22s ok=%-5v %5dms %s\n", step, tool, sr.OK, sr.DurationMS, firstLine(sr.Error))
		return body
	}

	call("1-status", "connector_status", map[string]any{"refresh": true})
	call("2-providers", "list_providers", map[string]any{})
	list := call("3-datasets", "list_datasets", map[string]any{"provider": o.Provider, "query": o.Query, "limit": 20})
	dataset := o.DatasetID
	if dataset == "" && list != nil {
		dataset = pickDataset(ctx, sess, o.Provider, list)
	}
	if dataset == "" {
		rep.Passed = false
		rep.Steps = append(rep.Steps, StepResult{Step: "4-metadata", Error: "no dataset with exactly one http+pull distribution"})
	} else {
		call("4-metadata", "get_dataset_metadata", map[string]any{"provider": o.Provider, "dataset_id": dataset})
		args := map[string]any{"provider": o.Provider, "dataset_id": dataset, "wait_seconds": o.WaitSeconds}
		if o.Path != "" {
			args["path"] = o.Path
		}
		if len(o.Params) > 0 {
			args["params"] = o.Params
		}
		q := call("5-query", "query_data_service", args)
		if q != nil && q["status"] != "ok" {
			rep.Passed = false
			rep.Steps[len(rep.Steps)-1].OK = false
			rep.Steps[len(rep.Steps)-1].Error = fmt.Sprintf("status %v: %v", q["status"], q["reason"])
		}
		if tid, _ := q["transfer_id"].(string); tid != "" {
			call("6-transfer", "get_transfer", map[string]any{"transfer_id": tid})
			call("7-requery", "query_data_service", map[string]any{"transfer_id": tid, "path": o.Path})
			call("8-stop", "stop_transfer", map[string]any{"transfer_id": tid})
		}
	}
	rep.Duration = time.Since(rep.Started).Round(time.Millisecond).String()
	enc := json.NewEncoder(o.Out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	return rep, nil
}

// pickDataset chooses the first listed dataset whose metadata shows exactly one http+pull distribution.
func pickDataset(ctx context.Context, sess *mcp.ClientSession, provider string, list map[string]any) string {
	items, _ := list["datasets"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "get_dataset_metadata",
			Arguments: map[string]any{"provider": provider, "dataset_id": id}})
		if err != nil || res.IsError {
			continue
		}
		b, _ := json.Marshal(res.StructuredContent)
		var md struct {
			Distributions []struct {
				Pull bool `json:"pull"`
			} `json:"distributions"`
			Offers []any `json:"offers"`
		}
		_ = json.Unmarshal(b, &md)
		pulls := 0
		for _, d := range md.Distributions {
			if d.Pull {
				pulls++
			}
		}
		if pulls == 1 && len(md.Offers) > 0 {
			return id
		}
	}
	return ""
}

// compact keeps reports readable: long arrays are cut to 3 items.
func compact(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if arr, ok := v.([]any); ok && len(arr) > 3 {
			out[k] = append(arr[:3:3], fmt.Sprintf("… %d more", len(arr)-3))
			continue
		}
		out[k] = v
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}
