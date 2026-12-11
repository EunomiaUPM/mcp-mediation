package mcpserver

import (
	"context"
	_ "embed"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCP Apps (spec 2026-01-26): a tool points at a ui:// resource that hosts render in a sandboxed iframe.
// DataViewURI is the view of query_data_service results.
const (
	appMIMEType = "text/html;profile=mcp-app"
	DataViewURI = "ui://mcp-dsagent/data-view"
)

//go:embed apps/data_view.html
var dataViewHTML string

// uiMeta links a tool to its view; the flat key is the deprecated form some hosts still read.
func uiMeta(uri string) mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"resourceUri": uri}, "ui/resourceUri": uri}
}

func (s *Server) registerApps() {
	if !s.cfg.Tools.Apps {
		return
	}
	// The view needs no network access: it only talks to the host, so the default CSP stays as strict as it is.
	resMeta := mcp.Meta{"ui": map[string]any{"prefersBorder": false}}
	s.mcp.AddResource(&mcp.Resource{URI: DataViewURI, Name: "data-view", Title: "Dataspace data view",
		MIMEType: appMIMEType, Meta: resMeta,
		Description: "Interactive table and chart for query_data_service results (MCP Apps view)"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: DataViewURI,
				MIMEType: appMIMEType, Text: dataViewHTML, Meta: resMeta}}}, nil
		})
}
