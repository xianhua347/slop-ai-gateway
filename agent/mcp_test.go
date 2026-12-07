package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMCPToolSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int
			Method string
			Params map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var result any
		if req.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "s" {
			t.Error("missing session")
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s")
			result = map[string]string{"protocolVersion": "2025-03-26"}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]string{"type": "object"}}}}
		case "tools/call":
			if req.Params["name"] != "echo" {
				t.Error(req.Params)
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "ok"}}}
		default:
			t.Error(req.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer srv.Close()
	tools, err := MCPTools(context.Background(), srv.URL, srv.Client())
	if err != nil || len(tools) != 1 {
		t.Fatalf("%v %v", tools, err)
	}
	if _, err := tools[0].Run(context.Background(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
}
