package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

// Each fixture exercises two real HTTP exchanges through the streaming tool loop.
func TestStreamToolRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		p             gateway.Protocol
		first, answer []string
		history       []string
	}{
		{gateway.Responses, []string{`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c","name":"double","arguments":"{\"n\":2}"}}`, `{"type":"response.completed"}`}, []string{`{"type":"response.output_text.delta","delta":"four"}`, `{"type":"response.completed"}`}, []string{"function_call_output", `"output":"4"`}},
		{gateway.Chat, []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"double","arguments":"{\"n\":"}}]}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]"}, []string{`{"choices":[{"delta":{"content":"four"}}]}`, "[DONE]"}, []string{`"role":"tool"`, `"tool_call_id":"c"`}},
		{gateway.Claude, []string{`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}}`, `{"type":"content_block_stop","index":0}`, `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"double","input":{}}}`, `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"n\":2}"}}`, `{"type":"content_block_stop","index":1}`, `{"type":"message_stop"}`}, []string{`{"type":"content_block_delta","delta":{"type":"text_delta","text":"four"}}`, `{"type":"message_stop"}`}, []string{"tool_result", `"signature":"signed"`, `"content":"4"`}},
		{gateway.Gemini, []string{`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"opaque","functionCall":{"id":"c","name":"double","args":{"n":2}}}]}}]}`}, []string{`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"four"}]}}]}`}, []string{"functionResponse", `"thoughtSignature":"opaque"`, `"result":"4"`}},
		{gateway.Qwen, []string{`{"output":{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c","function":{"name":"double","arguments":"{\"n\":2}"}}]}}]}}`}, []string{`{"output":{"choices":[{"finish_reason":"stop","message":{"content":"four"}}]}}`}, []string{`"role":"tool"`, `"content":"4"`}},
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
			tool, err := ai.NewTool("double", "double", func(ctx context.Context, i input) (int, error) { return 2 * i.N, nil })
			if err != nil {
				t.Fatal(err)
			}
			ctx := gateway.WithClient(context.Background(), gateway.New(gateway.Config{Providers: map[string]gateway.Provider{"p": &gateway.HTTPProvider{Protocol: tc.p, BaseURL: srv.URL}}}))
			var events []string
			var answer string
			for e, err := range ai.StreamText(ctx, ai.TextRequest{Model: "p/m", Prompt: "double 2", MaxSteps: 2, Tools: []ai.Tool{tool}}).Events() {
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

func TestReActAndObject(t *testing.T) {
	type input struct {
		Count int `json:"count" description:"Quantity"`
	}
	type answer struct {
		Total int `json:"total"`
	}
	tool, err := ai.NewTool("double", "double an integer", func(ctx context.Context, in input) (int, error) { return in.Count * 2, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(context.Background(), []byte(`{}`)); err == nil {
		t.Fatal("missing tool argument")
	}
	calls := 0
	ctx := modelContext(func(_ context.Context, r gateway.TextRequest, _ bool, y func(gateway.Event) error) error {
		calls++
		if r.Schema["properties"] == nil || r.Tools[0].Parameters["required"] == nil {
			t.Fatal("missing schema")
		}
		if len(r.Messages) == 1 {
			if err := y(gateway.Event{Type: "text", Text: "checking"}); err != nil {
				return err
			}
			return y(gateway.Event{Type: "tool_call", Call: &gateway.Call{ID: "1", Name: "double", Arguments: `{"count":3}`}})
		}
		m := r.Messages[len(r.Messages)-1]
		if m.Content != "6" || m.Role != "tool" || m.CallID != "1" {
			t.Fatalf("%+v", m)
		}
		return y(gateway.Event{Type: "text", Text: `{"total":6}`})
	})
	got, err := ai.GenerateObject[answer](ctx, ai.TextRequest{Model: "fixture/m", Prompt: "double", Tools: []ai.Tool{tool}, MaxSteps: 2})
	if err != nil || got.Total != 6 || calls != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestToolLoopStopsBeforeExtraExecution(t *testing.T) {
	type empty struct{}
	runs := 0
	tool, err := ai.NewTool("count", "count runs", func(context.Context, empty) (int, error) { runs++; return runs, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx := modelContext(func(_ context.Context, _ gateway.TextRequest, _ bool, emit func(gateway.Event) error) error {
		return emit(gateway.Event{Type: "tool_call", Call: &gateway.Call{ID: "id", Name: "count", Arguments: "{}"}})
	})
	req := ai.TextRequest{Model: "fixture/text", Prompt: "count", Tools: []ai.Tool{tool}, MaxSteps: 2}
	for _, err := range ai.StreamText(ctx, req).Events() {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if runs != 0 {
		t.Fatal("executed tool after consumer stopped")
	}
	if _, err := ai.GenerateText(ctx, req); !errors.Is(err, ai.ErrStepLimit) || runs != 1 {
		t.Fatal(err, runs)
	}
}
