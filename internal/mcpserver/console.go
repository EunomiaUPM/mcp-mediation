package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Console lets the admin GUI list and call tools through a real in-memory MCP session, so console calls go
// through the same validation, gate, audit and metrics as any client's.
type Console struct {
	srv  *Server
	once sync.Once
	sess *mcp.ClientSession
	err  error
}

func (s *Server) Console() *Console { return &Console{srv: s} }

func (c *Console) session() (*mcp.ClientSession, error) {
	c.once.Do(func() {
		st, ct := mcp.NewInMemoryTransports()
		go func() { _ = c.srv.mcp.Run(context.Background(), st) }()
		client := mcp.NewClient(&mcp.Implementation{Name: "mcp-dsagent-console", Version: c.srv.Version}, nil)
		c.sess, c.err = client.Connect(context.Background(), ct, nil)
	})
	return c.sess, c.err
}

// Tools returns the tool definitions exactly as MCP clients see them.
func (c *Console) Tools(ctx context.Context) (json.RawMessage, error) {
	sess, err := c.session()
	if err != nil {
		return nil, err
	}
	res, err := sess.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res.Tools)
}

// Call runs one tool; isError mirrors the MCP result flag and body is its JSON payload.
func (c *Console) Call(ctx context.Context, name string, args map[string]any) (body json.RawMessage, isError bool, err error) {
	sess, err := c.session()
	if err != nil {
		return nil, false, err
	}
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		// Schema violations are rejected by the SDK as JSON-RPC errors, before the tool pipeline.
		b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": "invalid_argument", "message": err.Error(), "retryable": false}})
		return b, true, nil
	}
	if res.IsError {
		for _, ct := range res.Content {
			if tc, ok := ct.(*mcp.TextContent); ok {
				if json.Valid([]byte(tc.Text)) {
					return json.RawMessage(tc.Text), true, nil
				}
				// The SDK reports input-schema violations as plain text.
				b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": "invalid_argument", "message": tc.Text, "retryable": false}})
				return b, true, nil
			}
		}
		return nil, true, fmt.Errorf("tool error without content")
	}
	b, err := json.Marshal(res.StructuredContent)
	return b, false, err
}
