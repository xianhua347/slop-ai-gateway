// Package gateway provides a unified model API and per-call traffic policies.
package gateway

import (
	"context"
	"errors"
	"iter"
	"sync"
	"sync/atomic"

	"github.com/xianhua347/slop-ai-gateway/internal/jsonschema"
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
	Stream  bool                         `json:"stream,omitempty"`
	OnEvent func(context.Context, Event) `json:"-"`
	// SkipCache forces fresh generation for operations such as regenerating a reply.
	SkipCache       bool             `json:"-"`
	Model           string           `json:"model"`
	Prompt          string           `json:"prompt,omitempty"`
	Messages        []Message        `json:"messages,omitempty"`
	MaxTokens       int              `json:"max_tokens,omitempty"`
	Tools           []ToolDefinition `json:"-"`
	ProviderOptions map[string]any   `json:"provider_options,omitempty"`
	Schema          map[string]any   `json:"-"`
}
type Usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}
type Event struct {
	Images []Image `json:"images,omitempty"`
	Type   string  `json:"type"`
	Text   string  `json:"text,omitempty"`
	Call   *Call   `json:"call,omitempty"`
	Usage  *Usage  `json:"usage,omitempty"`
}
type Result struct {
	Images []Image `json:"images,omitempty"`
	Text   string  `json:"text"`
	Usage  Usage   `json:"usage"`
	Calls  []Call  `json:"tool_calls,omitempty"`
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

// NewStream wraps a lazy, single-use sequence of model or orchestration events.
func NewStream(events iter.Seq2[Event, error]) Stream {
	var consumed atomic.Bool
	return Stream{func(y func(Event, error) bool) {
		if consumed.Swap(true) {
			y(Event{}, errors.New("stream already consumed"))
			return
		}
		events(y)
	}}
}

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

// TextEvents executes the selected transport and exposes its events to orchestrators.
func TextEvents(ctx context.Context, r TextRequest) Stream {
	stream := client(ctx).stream(ctx, r, r.Stream)
	if !r.Stream || r.OnEvent == nil {
		return stream
	}
	return Stream{func(yield func(Event, error) bool) {
		for event, err := range stream.Events() {
			if err == nil {
				r.OnEvent(ctx, event)
			}
			if !yield(event, err) {
				return
			}
		}
	}}
}
func StreamText(ctx context.Context, r TextRequest) Stream {
	r.Stream = true
	return TextEvents(ctx, r)
}
func GenerateText(ctx context.Context, r TextRequest) (Result, error) {
	return TextEvents(ctx, r).Result()
}

// Result consumes a single model response.
func (s Stream) Result() (result Result, err error) {
	for e, err := range s.Events() {
		if err != nil {
			return result, err
		}
		switch e.Type {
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
	return client(ctx).image(ctx, r, nil)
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
	err = jsonschema.Decode([]byte(res.Text), r.Schema, &out)
	return
}

// ToolDefinition is the model-facing tool schema used by provider adapters.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  map[string]any
}

func Schema[T any]() (map[string]any, error) { return jsonschema.For[T]() }
