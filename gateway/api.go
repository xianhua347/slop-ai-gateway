// Package gateway provides a unified model API and per-call traffic policies.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"reflect"
	"strings"
	"sync"
)

type Metadata struct{ TenantID, RequestID, AgentID string }
type metaKey struct{}

func WithMetadata(ctx context.Context, m Metadata) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}
func MetadataFrom(ctx context.Context) Metadata { m, _ := ctx.Value(metaKey{}).(Metadata); return m }

type Call struct {
	prelude    []any
	geminiPart map[string]any
	ID         string `json:"id"`
	Name       string `json:"name"`
	Arguments  string `json:"arguments"`
}
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Calls   []Call `json:"tool_calls,omitempty"`
	CallID  string `json:"tool_call_id,omitempty"`
	Name    string `json:"name,omitempty"`
}
type TextRequest struct {
	Model           string         `json:"model"`
	Prompt          string         `json:"prompt,omitempty"`
	Messages        []Message      `json:"messages,omitempty"`
	MaxTokens       int            `json:"max_tokens,omitempty"`
	MaxSteps        int            `json:"max_steps,omitempty"`
	Tools           []Tool         `json:"-"`
	ProviderOptions map[string]any `json:"provider_options,omitempty"`
	Schema          map[string]any `json:"-"`
}
type Usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}
type Event struct {
	Type  string `json:"type"`
	Text  string `json:"text,omitempty"`
	Call  *Call  `json:"call,omitempty"`
	Usage *Usage `json:"usage,omitempty"`
}
type Result struct {
	Text  string `json:"text"`
	Usage Usage  `json:"usage"`
	Calls []Call `json:"tool_calls,omitempty"`
}
type ImageRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Size   string `json:"size,omitempty"`
}
type Image struct {
	URL    string `json:"url,omitempty"`
	Base64 string `json:"base64,omitempty"`
	MIME   string `json:"mime_type,omitempty"`
}
type Stream struct{ events iter.Seq2[Event, error] }

func (s Stream) Events() iter.Seq2[Event, error] { return s.events }
func (s Stream) Text() iter.Seq2[string, error] {
	return func(y func(string, error) bool) {
		for e, err := range s.events {
			if err != nil {
				y("", err)
				return
			}
			if e.Type == "text" && !y(e.Text, nil) {
				return
			}
		}
	}
}

type clientKey struct{}

func WithClient(ctx context.Context, c *Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

var defaults = sync.OnceValue(FromEnvironment)

func client(ctx context.Context) *Client {
	if c, ok := ctx.Value(clientKey{}).(*Client); ok {
		return c
	}
	return defaults()
}
func StreamText(ctx context.Context, r TextRequest) Stream { return client(ctx).stream(ctx, r, true) }
func GenerateText(ctx context.Context, r TextRequest) (result Result, err error) {
	for e, err := range client(ctx).stream(ctx, r, false).Events() {
		if err != nil {
			return result, err
		}
		switch e.Type {
		case "step_start":
			result.Text = ""
			result.Calls = nil
		case "text":
			result.Text += e.Text
		case "usage":
			result.Usage.Input += e.Usage.Input
			result.Usage.Output += e.Usage.Output
		case "tool_call":
			result.Calls = append(result.Calls, *e.Call)
		}
	}
	return result, nil
}
func GenerateImage(ctx context.Context, r ImageRequest) ([]Image, error) {
	return client(ctx).image(ctx, r)
}
func GenerateObject[T any](ctx context.Context, r TextRequest) (out T, err error) {
	r.Schema, err = Schema[T]()
	if err != nil {
		return
	}
	res, err := GenerateText(ctx, r)
	if err != nil {
		return out, err
	}
	err = decodeTyped([]byte(res.Text), r.Schema, &out)
	return
}

type Tool struct {
	Name, Description string
	Parameters        map[string]any
	Run               func(context.Context, json.RawMessage) (any, error)
}

func NewTool[In, Out any](name, description string, run func(context.Context, In) (Out, error)) (Tool, error) {
	s, err := Schema[In]()
	if err != nil {
		return Tool{}, err
	}
	if s["type"] != "object" || run == nil || name == "" {
		return Tool{}, errors.New("tool requires a name, object input and handler")
	}
	return Tool{name, description, s, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var in In
		if err := decodeTyped(raw, s, &in); err != nil {
			return nil, err
		}
		return run(ctx, in)
	}}, nil
}
func Schema[T any]() (map[string]any, error) {
	return schema(reflect.TypeFor[T](), map[reflect.Type]bool{})
}
func schema(t reflect.Type, seen map[reflect.Type]bool) (map[string]any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if seen[t] {
		return nil, errors.New("recursive schema: " + t.String())
	}
	seen[t] = true
	defer delete(seen, t)
	s := map[string]any{}
	switch t.Kind() {
	case reflect.Struct:
		p := map[string]any{}
		req := []string{}
		for _, f := range reflect.VisibleFields(t) {
			if !f.IsExported() {
				continue
			}
			if f.Anonymous {
				return nil, errors.New("embedded fields unsupported")
			}
			tag := strings.Split(f.Tag.Get("json"), ",")
			n := tag[0]
			if n == "-" {
				continue
			}
			if n == "" {
				n = f.Name
			}
			v, err := schema(f.Type, seen)
			if err != nil {
				return nil, err
			}
			if d := f.Tag.Get("description"); d != "" {
				v["description"] = d
			}
			if _, exists := p[n]; exists {
				return nil, errors.New("duplicate JSON field " + n)
			}
			p[n] = v
			optional := false
			for _, o := range tag[1:] {
				if o == "string" {
					return nil, errors.New("string-encoded fields unsupported")
				}
				if o == "omitempty" {
					optional = true
				}
			}
			if !optional {
				req = append(req, n)
			}
		}
		s["type"] = "object"
		s["properties"] = p
		s["required"] = req
		s["additionalProperties"] = false
	case reflect.Slice, reflect.Array:
		v, err := schema(t.Elem(), seen)
		if err != nil {
			return nil, err
		}
		s["type"] = "array"
		s["items"] = v
		if t.Kind() == reflect.Array {
			s["minItems"] = t.Len()
			s["maxItems"] = t.Len()
		}
	case reflect.Bool:
		s["type"] = "boolean"
	case reflect.String:
		s["type"] = "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		s["type"] = "integer"
	case reflect.Float32, reflect.Float64:
		s["type"] = "number"
	default:
		return nil, errors.New("unsupported schema type: " + t.String())
	}
	return s, nil
}
func decodeTyped(raw []byte, s map[string]any, out any) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if err := checkShape(v, s); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func checkShape(v any, s map[string]any) error {
	if v == nil {
		return errors.New("unexpected null")
	}
	switch s["type"] {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return errors.New("expected object")
		}
		props := s["properties"].(map[string]any)
		for _, k := range s["required"].([]string) {
			if _, ok := obj[k]; !ok {
				return errors.New("missing field " + k)
			}
		}
		for k, val := range obj {
			p, ok := props[k]
			if !ok {
				return errors.New("unknown field " + k)
			}
			if err := checkShape(val, p.(map[string]any)); err != nil {
				return err
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return errors.New("expected array")
		}
		if n, ok := s["minItems"].(int); ok && len(a) != n {
			return errors.New("incorrect array length")
		}
		for _, val := range a {
			if err := checkShape(val, s["items"].(map[string]any)); err != nil {
				return err
			}
		}
	}
	return nil
}
