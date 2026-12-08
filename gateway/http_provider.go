package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var errUnbilled = errors.New("upstream request rejected before generation")

type Protocol string

const (
	Responses Protocol = "openai"
	Chat      Protocol = "openai-chat"
	Claude    Protocol = "anthropic"
	Gemini    Protocol = "gemini"
	Qwen      Protocol = "qwen"
)

type HTTPProvider struct {
	Protocol     Protocol
	BaseURL, Key string
	Client       *http.Client
	keyEnv       string
}

func EnvironmentProviders() map[string]Provider {
	out := map[string]Provider{}
	for _, v := range []struct {
		p         Protocol
		addr, key string
	}{{Responses, "https://api.openai.com", "OPENAI_API_KEY"}, {Chat, "https://api.openai.com", "OPENAI_API_KEY"}, {Claude, "https://api.anthropic.com", "ANTHROPIC_API_KEY"}, {Gemini, "https://generativelanguage.googleapis.com", "GEMINI_API_KEY"}, {Qwen, "https://dashscope.aliyuncs.com", "DASHSCOPE_API_KEY"}} {
		if v.p == Qwen && os.Getenv(v.key) == "" {
			v.key = "ALY_API_KEY"
		}
		out[string(v.p)] = &HTTPProvider{Protocol: v.p, BaseURL: v.addr, Key: os.Getenv(v.key), keyEnv: v.key}
	}
	return out
}
func FromEnvironment() *Client { return New(Config{Providers: EnvironmentProviders()}) }

type obj = map[string]any

func object(v any) obj { m, _ := v.(map[string]any); return m }
func list(v any) []any { a, _ := v.([]any); return a }
func str(v any) string { s, _ := v.(string); return s }
func num(v any) int    { n, _ := v.(float64); return int(n) }
func first(v any) obj {
	a := list(v)
	if len(a) == 0 {
		return nil
	}
	return object(a[0])
}
func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }
func idPath(s string) (string, error) {
	if strings.ContainsAny(s, "/\\?#") || s == "." || s == ".." {
		return "", ErrInvalid
	}
	return url.PathEscape(s), nil
}
func (p *HTTPProvider) post(ctx context.Context, path string, b obj, live bool) (*http.Response, error) {
	if p.keyEnv != "" && p.Key == "" {
		return nil, fmt.Errorf("%w: configure %s", errUnbilled, p.keyEnv)
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.BaseURL, "/")+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if live {
		req.Header.Set("Accept", "text/event-stream")
	}
	switch p.Protocol {
	case Claude:
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("x-api-key", p.Key)
	case Gemini:
		req.Header.Set("x-goog-api-key", p.Key)
	default:
		req.Header.Set("Authorization", "Bearer "+p.Key)
	}
	if p.Protocol == Qwen && live {
		req.Header.Set("X-DashScope-SSE", "enable")
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		if res.StatusCode == 400 || res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404 || res.StatusCode == 429 {
			return nil, fmt.Errorf("%w: %s HTTP %d", errUnbilled, p.Protocol, res.StatusCode)
		}
		return nil, fmt.Errorf("%s upstream HTTP %d", p.Protocol, res.StatusCode)
	}
	return res, nil
}
func (p *HTTPProvider) Text(ctx context.Context, r TextRequest, live bool, emit func(Event) error) error {
	path, b, err := p.payload(r, live)
	if err != nil {
		return err
	}
	res, err := p.post(ctx, path, b, live)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	state := parser{protocol: p.Protocol, emit: emit, parts: map[int]*Call{}}
	if !live {
		var v obj
		if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&v); err != nil {
			return err
		}
		return state.full(v)
	}
	err = readSSE(res.Body, 8<<20, func(line string) error {
		if line == "[DONE]" {
			state.done = true
			return nil
		}
		var v obj
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			return err
		}
		return state.delta(v)
	})
	if err != nil {
		return err
	}
	if !state.done {
		return errors.New("incomplete upstream stream")
	}
	return state.finish()
}

// readSSE also dispatches the last data frame if the upstream closes after it.
func readSSE(body io.Reader, limit int, event func(string) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), limit)
	var data strings.Builder
	flush := func() error {
		if data.Len() == 0 {
			return nil
		}
		err := event(strings.TrimSuffix(data.String(), "\n"))
		data.Reset()
		return err
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
		} else if payload, ok := strings.CutPrefix(line, "data:"); ok {
			payload = strings.TrimPrefix(payload, " ")
			if data.Len()+len(payload)+1 > limit {
				return errors.New("upstream SSE event too large")
			}
			data.WriteString(payload)
			data.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}
func (p *HTTPProvider) payload(r TextRequest, live bool) (string, obj, error) {
	path := ""
	b := obj{"model": r.Model}
	messages := []any{}
	system := []string{}
	tools := []any{}
	for _, t := range r.Tools {
		fn := obj{"name": t.Name, "description": t.Description, "parameters": t.Parameters}
		switch p.Protocol {
		case Gemini:
			delete(fn, "parameters")
			fn["parametersJsonSchema"] = t.Parameters
		case Claude:
			delete(fn, "parameters")
			fn["input_schema"] = t.Parameters
		case Responses:
			fn["type"] = "function"
		case Chat, Qwen:
			fn = obj{"type": "function", "function": fn}
		}
		tools = append(tools, fn)
	}
	geminiIDs := map[string]string{}
	previousTool := false
	for _, m := range r.Messages {
		if m.Role == "system" && (p.Protocol == Claude || p.Protocol == Gemini) {
			system = append(system, m.Content)
			continue
		}
		switch p.Protocol {
		case Chat, Qwen:
			v := obj{"role": m.Role, "content": m.Content}
			if m.Role == "tool" {
				v["tool_call_id"] = m.CallID
				v["name"] = m.Name
			}
			if len(m.Calls) > 0 {
				a := []any{}
				for _, c := range m.Calls {
					a = append(a, obj{"type": "function", "id": c.ID, "function": obj{"name": c.Name, "arguments": c.Arguments}})
				}
				v["tool_calls"] = a
			}
			messages = append(messages, v)
		case Responses:
			if m.Role == "tool" {
				messages = append(messages, obj{"type": "function_call_output", "call_id": m.CallID, "output": m.Content})
				continue
			}
			if m.Content != "" {
				messages = append(messages, obj{"role": m.Role, "content": m.Content})
			}
			for _, c := range m.Calls {
				messages = append(messages, c.prelude...)
				messages = append(messages, obj{"type": "function_call", "name": c.Name, "call_id": c.ID, "arguments": c.Arguments})
			}
		case Claude, Gemini:
			role := m.Role
			parts := []any{}
			if m.Role == "tool" {
				role = "user"
				if p.Protocol == Claude {
					parts = append(parts, obj{"type": "tool_result", "tool_use_id": m.CallID, "content": m.Content})
				} else {
					f := obj{"name": m.Name, "response": obj{"result": m.Content}}
					if id := geminiIDs[m.CallID]; id != "" {
						f["id"] = id
					}
					parts = append(parts, obj{"functionResponse": f})
				}
			} else {
				if m.Content != "" {
					part := obj{"text": m.Content}
					if p.Protocol == Claude {
						part["type"] = "text"
					}
					parts = append(parts, part)
				}
				for _, c := range m.Calls {
					var args obj
					if err := json.Unmarshal([]byte(c.Arguments), &args); err != nil {
						return "", nil, err
					}
					if p.Protocol == Claude {
						parts = append(c.prelude, parts...)
						parts = append(parts, obj{"type": "tool_use", "id": c.ID, "name": c.Name, "input": args})
					} else {
						if c.geminiPart != nil {
							geminiIDs[c.ID] = str(object(c.geminiPart["functionCall"])["id"])
							parts = append(parts, c.geminiPart)
							continue
						}
						parts = append(parts, obj{"functionCall": obj{"name": c.Name, "args": args}})
					}
				}
			}
			field := "content"
			if p.Protocol == Gemini {
				field = "parts"
				if role == "assistant" {
					role = "model"
				}
			}
			if previousTool && m.Role == "tool" {
				last := object(messages[len(messages)-1])
				last[field] = append(list(last[field]), parts...)
			} else {
				messages = append(messages, obj{"role": role, field: parts})
			}
			previousTool = m.Role == "tool"
		}
	}
	options := b
	switch p.Protocol {
	case Responses:
		path = "/v1/responses"
		b["input"] = messages
		b["max_output_tokens"] = r.MaxTokens
		b["stream"] = live
		if r.Schema != nil {
			b["text"] = obj{"format": obj{"type": "json_schema", "name": "result", "schema": r.Schema}}
		}
	case Chat:
		path = "/v1/chat/completions"
		b["messages"] = messages
		b["max_completion_tokens"] = r.MaxTokens
		b["stream"] = live
		if live {
			b["stream_options"] = obj{"include_usage": true}
		}
		if r.Schema != nil {
			b["response_format"] = obj{"type": "json_schema", "json_schema": obj{"name": "result", "schema": r.Schema}}
		}
	case Claude:
		path = "/v1/messages"
		b["messages"] = messages
		b["max_tokens"] = r.MaxTokens
		b["stream"] = live
		if len(system) > 0 {
			b["system"] = strings.Join(system, "\n")
		}
		if r.Schema != nil {
			b["output_config"] = obj{"format": obj{"type": "json_schema", "schema": r.Schema}}
		}
	case Gemini:
		id, err := idPath(r.Model)
		if err != nil {
			return "", nil, err
		}
		path = "/v1beta/models/" + id + ":generateContent"
		if live {
			path = "/v1beta/models/" + id + ":streamGenerateContent?alt=sse"
		}
		delete(b, "model")
		b["contents"] = messages
		options = obj{"maxOutputTokens": r.MaxTokens}
		b["generationConfig"] = options
		if r.Schema != nil {
			options["responseMimeType"] = "application/json"
			options["responseJsonSchema"] = r.Schema
		}
		if len(system) > 0 {
			b["systemInstruction"] = obj{"parts": []any{obj{"text": strings.Join(system, "\n")}}}
		}
		if len(tools) > 0 {
			tools = []any{obj{"functionDeclarations": tools}}
		}
	case Qwen:
		path = "/api/v1/services/aigc/text-generation/generation"
		options = obj{"result_format": "message", "max_tokens": r.MaxTokens}
		b["parameters"] = options
		if live {
			options["incremental_output"] = true
		}
		if r.Schema != nil {
			options["response_format"] = obj{"type": "json_object"}
			messages = append([]any{obj{"role": "system", "content": "Return JSON matching this schema: " + jsonText(r.Schema)}}, messages...)
		}
		if r.Model == "qwen3.8-flash" {
			path = "/api/v1/services/aigc/multimodal-generation/generation"
			delete(options, "result_format")
			for _, item := range messages {
				m := object(item)
				m["content"] = []any{obj{"text": m["content"]}}
			}
		}
		b["input"] = obj{"messages": messages}
	default:
		return "", nil, errors.New("unsupported protocol")
	}
	if len(tools) > 0 {
		if p.Protocol == Qwen {
			options["tools"] = tools
		} else {
			b["tools"] = tools
		}
	}
	for k, v := range r.ProviderOptions {
		switch k {
		case "model", "stream", "input", "messages", "tools", "max_tokens", "max_completion_tokens", "max_output_tokens", "maxOutputTokens", "n", "candidateCount", "store", "background", "conversation":
			return "", nil, fmt.Errorf("%w: reserved provider option %s", ErrInvalid, k)
		}
		if _, exists := options[k]; exists {
			return "", nil, fmt.Errorf("%w: option conflicts with %s", ErrInvalid, k)
		}
		options[k] = v
	}
	return path, b, nil
}
