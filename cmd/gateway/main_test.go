package main

import (
	"encoding/json"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPGateway(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream-test" {
			t.Error("wrong upstream identity")
		}
		if r.URL.Path == "/v1/images/generations" {
			io.WriteString(w, `{"data":[{"url":"https://example.org/test.png"}]}`)
			return
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\"}\n\n")
			return
		}
		io.WriteString(w, `{"output":[{"content":[{"text":"ok"}]}]}`)
	}))
	defer up.Close()
	t.Setenv("TEST_VKEY", "test-virtual")
	cfg := settings{Tenants: map[string]tenant{"demo": {KeyEnv: "TEST_VKEY", AllowAgentRuns: true, Policy: gateway.Policy{Models: []string{"openai/allowed"}}}}, Aliases: map[string]string{"assistant": "openai/allowed"}, Agents: []agentConfig{{Name: "one", Model: "assistant"}}}
	s, err := newServer(cfg, map[string]gateway.Provider{"openai": &gateway.HTTPProvider{Protocol: gateway.Responses, BaseURL: up.URL, Key: "upstream-test"}})
	if err != nil {
		t.Fatal(err)
	}
	h := s.routes()
	for _, c := range []struct {
		key, path, body string
		code            int
		contains        string
	}{
		{"", "/v1/text", "{}", 401, "invalid virtual key"}, {"test-virtual", "/v1/text", `{"model":"openai/no","prompt":"test"}`, 403, "Forbidden"}, {"test-virtual", "/v1/text", `{"model":"assistant","prompt":"test","tenant":"other"}`, 400, "invalid JSON"}, {"test-virtual", "/v1/text", `{"model":"assistant","prompt":"test"}`, 200, `"text":"ok"`}, {"test-virtual", "/v1/text/stream", `{"model":"assistant","prompt":"test"}`, 200, `"type":"text"`}, {"test-virtual", "/v1/agents/run", `{"session":"x","prompt":"test"}`, 200, "chain_done"},
		{"test-virtual", "/v1/text", `{"model":"assistant","prompt":"test","stream":true}`, 200, "data: "},
		{"test-virtual", "/v1/images", `{"model":"assistant","prompt":"test","stream":true}`, 200, `"type":"image_completed"`},
		{"test-virtual", "/v1/images", `{"model":"assistant","prompt":"test","stream":false}`, 200, `[{"url":`},
		{"test-virtual", "/v1/agents/run", `{"prompt":"test","stream":false}`, 200, `{"text":"ok"`},
	} {
		r := httptest.NewRequest("POST", c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+c.key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.contains) {
			t.Fatalf("%s got %d %s", c.path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	var status map[string]string
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status["status"] != "ok" {
		t.Fatal(w.Body.String())
	}
}
