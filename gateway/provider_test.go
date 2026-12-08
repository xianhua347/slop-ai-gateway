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

func TestNativeText(t *testing.T) {
	for _, v := range []struct {
		p                               Protocol
		path, field, answer, chunk, end string
	}{
		{Responses, "/v1/responses", "input", `{"output":[{"content":[{"text":"ok"}]}],"usage":{"input_tokens":2,"output_tokens":1}}`, `{"type":"response.output_text.delta","delta":"ok"}`, `{"type":"response.completed","response":{"usage":{"input_tokens":2,"output_tokens":1}}}`},
		{Chat, "/v1/chat/completions", "messages", `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`, `{"choices":[{"delta":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`, "[DONE]"},
		{Claude, "/v1/messages", "messages", `{"content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":2,"output_tokens":1}}`, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`, `{"type":"message_stop"}`},
		{Gemini, "/v1beta/models/m", "contents", `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1}}`, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`, ""},
		{Qwen, "/api/v1/services/aigc/text-generation/generation", "input", `{"output":{"choices":[{"message":{"content":"ok"}}]},"usage":{"input_tokens":2,"output_tokens":1}}`, `{"output":{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}}`, ""},
	} {
		t.Run(string(v.p), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				live := r.Header.Get("Accept") == "text/event-stream"
				path := v.path
				if v.p == Gemini {
					if live {
						path += ":streamGenerateContent"
					} else {
						path += ":generateContent"
					}
				}
				if r.URL.Path != path {
					t.Errorf("path %s", r.URL.Path)
				}
				var payload obj
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload[v.field] == nil {
					t.Errorf("bad payload %v", payload)
				}
				switch v.p {
				case Claude:
					if r.Header.Get("x-api-key") != "test" {
						t.Error("auth")
					}
				case Gemini:
					if r.Header.Get("x-goog-api-key") != "test" {
						t.Error("auth")
					}
				default:
					if r.Header.Get("Authorization") != "Bearer test" {
						t.Error("auth")
					}
				}
				if live {
					fmt.Fprintf(w, "data: %s\n\n", v.chunk)
					if v.end != "" {
						fmt.Fprintf(w, "data: %s\n\n", v.end)
					}
				} else {
					io.WriteString(w, v.answer)
				}
			}))
			defer srv.Close()
			ctx := WithClient(context.Background(), New(Config{Providers: map[string]Provider{"p": &HTTPProvider{Protocol: v.p, BaseURL: srv.URL, Key: "test"}}}))
			req := TextRequest{Model: "p/m", Prompt: "hello"}
			res, err := GenerateText(ctx, req)
			if err != nil || res.Text != "ok" || res.Usage != (Usage{2, 1}) {
				t.Fatalf("%+v %v", res, err)
			}
			var out string
			for s, err := range StreamText(ctx, req).Text() {
				if err != nil {
					t.Fatal(err)
				}
				out += s
			}
			if out != "ok" {
				t.Fatal(out)
			}
		})
	}
}
func TestImageAdapters(t *testing.T) {
	for _, v := range []struct {
		p                   Protocol
		model, path, result string
	}{
		{Responses, "gpt-image-1", "/v1/images/generations", `{"data":[{"b64_json":"eA=="}]}`}, {Gemini, "imagen-4", "/v1beta/models/imagen-4:predict", `{"predictions":[{"bytesBase64Encoded":"eA==","mimeType":"image/png"}]}`}, {Gemini, "gemini-image", "/v1beta/models/gemini-image:generateContent", `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"eA==","mimeType":"image/png"}}]}}]}`}, {Qwen, "qwen-image", "/api/v1/services/aigc/multimodal-generation/generation", `{"output":{"choices":[{"message":{"content":[{"image":"https://example.com/sample.png"}]}}]}}`},
	} {
		t.Run(v.model, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != v.path {
					t.Error(r.URL.Path)
				}
				io.WriteString(w, v.result)
			}))
			defer srv.Close()
			p := HTTPProvider{Protocol: v.p, BaseURL: srv.URL}
			imgs, err := p.Image(context.Background(), ImageRequest{Model: v.model, Prompt: "x"})
			if err != nil || len(imgs) != 1 || imgs[0].Base64 == "" && imgs[0].URL == "" {
				t.Fatalf("%+v %v", imgs, err)
			}
		})
	}
}
func TestTruncatedStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
	}))
	defer srv.Close()
	p := HTTPProvider{Protocol: Responses, BaseURL: srv.URL}
	err := p.Text(context.Background(), TextRequest{}, true, func(Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatal(err)
	}
}

func TestQwenFlashMultimodalText(t *testing.T) {
	p := HTTPProvider{Protocol: Qwen}
	r := TextRequest{Model: "qwen3.8-flash", Messages: []Message{{Role: "user", Content: "hello"}}}
	path, body, err := p.payload(r, true)
	if err != nil || path != "/api/v1/services/aigc/multimodal-generation/generation" {
		t.Fatalf("route %q: %v", path, err)
	}
	msg := first(object(body["input"])["messages"])
	if first(msg["content"])["text"] != "hello" || object(body["parameters"])["incremental_output"] != true {
		t.Fatalf("unexpected payload: %v", body)
	}
	var text string
	parser := parser{protocol: Qwen, emit: func(e Event) error { text += e.Text; return nil }}
	choice := obj{"message": obj{"content": []any{obj{"text": "one"}, obj{"text": "two"}}}, "finish_reason": "stop"}
	if err := parser.delta(obj{"output": obj{"choices": []any{choice}}}); err != nil || text != "onetwo" || !parser.done {
		t.Fatalf("text %q: %v", text, err)
	}
}
