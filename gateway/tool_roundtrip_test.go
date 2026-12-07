package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Each fixture exercises two real HTTP exchanges through the streaming tool loop.
func TestStreamToolRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		p             Protocol
		first, answer []string
		history       []string
	}{
		{Responses, []string{`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c","name":"double","arguments":"{\"n\":2}"}}`, `{"type":"response.completed"}`}, []string{`{"type":"response.output_text.delta","delta":"four"}`, `{"type":"response.completed"}`}, []string{"function_call_output", `"output":"4"`}},
		{Chat, []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"double","arguments":"{\"n\":"}}]}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]"}, []string{`{"choices":[{"delta":{"content":"four"}}]}`, "[DONE]"}, []string{`"role":"tool"`, `"tool_call_id":"c"`}},
		{Claude, []string{`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}}`, `{"type":"content_block_stop","index":0}`, `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"double","input":{}}}`, `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"n\":2}"}}`, `{"type":"content_block_stop","index":1}`, `{"type":"message_stop"}`}, []string{`{"type":"content_block_delta","delta":{"type":"text_delta","text":"four"}}`, `{"type":"message_stop"}`}, []string{"tool_result", `"signature":"signed"`, `"content":"4"`}},
		{Gemini, []string{`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"opaque","functionCall":{"id":"c","name":"double","args":{"n":2}}}]}}]}`}, []string{`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"four"}]}}]}`}, []string{"functionResponse", `"thoughtSignature":"opaque"`, `"result":"4"`}},
		{Qwen, []string{`{"output":{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c","function":{"name":"double","arguments":"{\"n\":2}"}}]}}]}}`}, []string{`{"output":{"choices":[{"finish_reason":"stop","message":{"content":"four"}}]}}`}, []string{`"role":"tool"`, `"content":"4"`}},
	} {
		t.Run(string(tc.p), func(t *testing.T) {
			n := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				raw, _ := io.ReadAll(r.Body)
				var body map[string]any
				if json.Unmarshal(raw, &body) != nil {
					t.Error("malformed payload")
				}
				chunks := tc.first
				if n == 2 {
					chunks = tc.answer
					for _, part := range tc.history {
						if !strings.Contains(string(raw), part) {
							t.Errorf("missing %s in %s", part, raw)
						}
					}
				}
				for _, chunk := range chunks {
					fmt.Fprintf(w, "data: %s\n\n", chunk)
				}
			}))
			defer srv.Close()
			type input struct {
				N int `json:"n"`
			}
			tool, err := NewTool("double", "double", func(ctx context.Context, i input) (int, error) { return 2 * i.N, nil })
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithClient(context.Background(), New(Config{Providers: map[string]Provider{"p": &HTTPProvider{Protocol: tc.p, BaseURL: srv.URL}}}))
			var events []string
			var answer string
			for e, err := range StreamText(ctx, TextRequest{Model: "p/m", Prompt: "double 2", MaxSteps: 2, Tools: []Tool{tool}}).Events() {
				if err != nil {
					t.Fatal(err)
				}
				events = append(events, e.Type)
				if e.Type == "text" {
					answer += e.Text
				}
			}
			if n != 2 || answer != "four" || strings.Join(events, ",") != "tool_call,tool_result,step_start,text" {
				t.Fatalf("%d %s %v", n, answer, events)
			}
		})
	}
}
