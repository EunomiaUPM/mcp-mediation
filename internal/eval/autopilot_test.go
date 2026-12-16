package eval

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// The autopilot agrees the provider process the MCP opened and leaves one a person opened alone.
func TestAutopilotOnlyApprovesTheMCPsNegotiations(t *testing.T) {
	consumer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"id": "c-mcp", "role": "Consumer", "state": "REQUESTED", "properties": map[string]any{"eunomia:agent": "mcp"},
				"correlation": map[string]any{"consumerPid": "pid-mcp"}},
			{"id": "c-gui", "role": "Consumer", "state": "REQUESTED", "properties": map[string]any{},
				"correlation": map[string]any{"consumerPid": "pid-gui"}},
		}})
	}))
	defer consumer.Close()

	var mu sync.Mutex
	var agreed []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body struct {
				ID string `json:"@id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			agreed = append(agreed, body.ID)
			mu.Unlock()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"id": "p-mcp", "role": "Provider", "state": "REQUESTED", "correlation": map[string]any{"consumerPid": "pid-mcp"}},
			{"id": "p-gui", "role": "Provider", "state": "REQUESTED", "correlation": map[string]any{"consumerPid": "pid-gui"}},
		}})
	}))
	defer provider.Close()

	NewAutopilot(provider.URL, consumer.URL, "mcp", io.Discard).Tick(context.Background())

	if len(agreed) != 1 || agreed[0] != "p-mcp" {
		t.Fatalf("agreed %v, want only p-mcp", agreed)
	}
}

// Without the consumer's list the autopilot cannot tell whose a process is, so it does nothing.
func TestAutopilotDoesNothingWhenTheConsumerIsUnreachable(t *testing.T) {
	posts := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"id": "p", "role": "Provider", "state": "REQUESTED", "correlation": map[string]any{"consumerPid": "pid"}},
		}})
	}))
	defer provider.Close()

	NewAutopilot(provider.URL, "http://127.0.0.1:1", "mcp", io.Discard).Tick(context.Background())

	if posts != 0 {
		t.Fatalf("%d calls to the provider, want none", posts)
	}
}
