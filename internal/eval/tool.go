package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

// ToolCommand is a one-shot MCP client: "tool list" and "tool call NAME [JSON]" against a spawned stdio server.
func ToolCommand() *cobra.Command {
	var endpoint, token string
	connect := func(c *cobra.Command) (*mcp.ClientSession, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "mcp-dsagent-tool", Version: "1"}, nil)
		if endpoint != "" {
			return client.Connect(c.Context(), &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: authClient(token)}, nil)
		}
		exe, _ := os.Executable()
		args := []string{"serve", "--transport", "stdio"}
		if f := c.Flag("config"); f != nil && f.Value.String() != "" {
			args = append(args, "--config", f.Value.String())
		}
		cmd := exec.CommandContext(c.Context(), exe, args...)
		cmd.Env = append(os.Environ(), "MCPDS_ADMIN_ENABLED=false", "MCPDS_TELEMETRY_LOG_LEVEL=error")
		cmd.Stderr = os.Stderr
		return client.Connect(c.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	}
	root := &cobra.Command{Use: "tool", Short: "Call the server's tools from the shell (debugging, scripted agents)"}
	root.PersistentFlags().StringVar(&endpoint, "endpoint", "", "Streamable HTTP endpoint (default: spawn this binary over stdio)")
	root.PersistentFlags().StringVar(&token, "token", os.Getenv("MCPDS_EVAL_TOKEN"), "bearer token for --endpoint")
	list := &cobra.Command{Use: "list", Short: "List tools with their descriptions and input schemas", RunE: func(c *cobra.Command, _ []string) error {
		sess, err := connect(c)
		if err != nil {
			return err
		}
		defer sess.Close()
		res, err := sess.ListTools(c.Context(), nil)
		if err != nil {
			return err
		}
		out := []map[string]any{}
		for _, t := range res.Tools {
			out = append(out, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.InputSchema})
		}
		return printJSON(c, out)
	}}
	call := &cobra.Command{Use: "call NAME [JSON_ARGS]", Short: "Call one tool and print its result", Args: cobra.RangeArgs(1, 2),
		RunE: func(c *cobra.Command, args []string) error {
			var in map[string]any
			if len(args) == 2 {
				if err := json.Unmarshal([]byte(args[1]), &in); err != nil {
					return fmt.Errorf("arguments must be a JSON object: %w", err)
				}
			}
			ctx, cancel := context.WithTimeout(c.Context(), 5*time.Minute)
			defer cancel()
			c.SetContext(ctx)
			sess, err := connect(c)
			if err != nil {
				return err
			}
			defer sess.Close()
			res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: args[0], Arguments: in})
			if err != nil {
				return err
			}
			if res.IsError {
				for _, ct := range res.Content {
					if tc, ok := ct.(*mcp.TextContent); ok {
						fmt.Fprintln(c.OutOrStdout(), tc.Text)
					}
				}
				return fmt.Errorf("tool returned an error")
			}
			return printJSON(c, res.StructuredContent)
		}}
	root.AddCommand(list, call)
	return root
}

// AutopilotCommand approves this MCP's negotiations on a provider ds-agent until interrupted (dev and tests only).
func AutopilotCommand() *cobra.Command {
	var provider, consumer, initiator string
	cmd := &cobra.Command{Use: "autopilot", Short: "Act as the provider operator for this MCP's negotiations only (dev only)",
		RunE: func(c *cobra.Command, _ []string) error {
			NewAutopilot(provider, consumer, initiator, c.ErrOrStderr()).Run(c.Context())
			return nil
		}}
	cmd.Flags().StringVar(&provider, "provider-url", "http://127.0.0.1:1200", "provider ds-agent base URL")
	cmd.Flags().StringVar(&consumer, "consumer-url", "http://127.0.0.1:1100", "consumer ds-agent the MCP talks to")
	cmd.Flags().StringVar(&initiator, "initiator", "mcp", "eunomia:agent tag of the processes to approve")
	return cmd
}

func printJSON(c *cobra.Command, v any) error {
	enc := json.NewEncoder(c.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
