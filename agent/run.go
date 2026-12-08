package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/xianhua347/slop-ai-gateway/gateway"
)

var ErrStepLimit = errors.New("tool step limit reached")

// TextRequest describes one agent run. MaxSteps counts model calls; zero means one.
type TextRequest struct {
	Model, Prompt       string
	Messages            []Message
	MaxTokens, MaxSteps int
	Tools               []Tool
	ProviderOptions     map[string]any
	Schema              map[string]any
	Stream, SkipCache   bool
	OnEvent             func(context.Context, ModelEvent)
}

type ImageToolResult struct{ Images []GeneratedImage }

// TextEvents drives a tool loop, sending one independently governed request per model step.
func TextEvents(ctx context.Context, r TextRequest) Stream {
	return Stream{events: gateway.NewStream(func(yield func(ModelEvent, error) bool) {
		limit := r.MaxSteps
		if limit == 0 {
			limit = 1
		}
		if limit < 1 || limit > 64 {
			yield(ModelEvent{}, gateway.ErrInvalid)
			return
		}
		req := gateway.TextRequest{
			Model:           r.Model,
			Messages:        slices.Clone(r.Messages),
			MaxTokens:       r.MaxTokens,
			ProviderOptions: r.ProviderOptions,
			Schema:          r.Schema,
			Stream:          r.Stream,
			SkipCache:       r.SkipCache,
		}
		if r.Prompt != "" {
			req.Messages = append(req.Messages, Message{Role: "user", Content: r.Prompt})
		}
		handlers := make(map[string]Tool, len(r.Tools))
		for _, t := range r.Tools {
			if t.Name == "" || t.Run == nil || handlers[t.Name].Run != nil {
				yield(ModelEvent{}, gateway.ErrInvalid)
				return
			}
			req.Tools = append(req.Tools, gateway.ToolDefinition{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
			handlers[t.Name] = t
		}
		emit := func(e ModelEvent) bool {
			if r.Stream && r.OnEvent != nil {
				r.OnEvent(ctx, e)
			}
			return yield(e, nil)
		}
		for step := 1; step <= limit; step++ {
			if err := ctx.Err(); err != nil {
				yield(ModelEvent{}, err)
				return
			}
			if step > 1 && !emit(ModelEvent{Type: "step_start"}) {
				return
			}
			var calls []Call
			var body strings.Builder
			for e, err := range gateway.TextEvents(ctx, req).Events() {
				if err != nil {
					yield(ModelEvent{}, err)
					return
				}
				if !emit(e) {
					return
				}
				switch e.Type {
				case "text":
					body.WriteString(e.Text)
				case "tool_call":
					calls = append(calls, *e.Call)
				}
			}
			if len(calls) == 0 || limit == 1 {
				return
			}
			if step == limit {
				yield(ModelEvent{}, ErrStepLimit)
				return
			}
			req.Messages = append(req.Messages, Message{Role: "assistant", Content: body.String(), Calls: calls})
			for _, call := range calls {
				if err := ctx.Err(); err != nil {
					yield(ModelEvent{}, err)
					return
				}
				t, ok := handlers[call.Name]
				if !ok {
					yield(ModelEvent{}, fmt.Errorf("unknown tool %q", call.Name))
					return
				}
				event, err := t.execute(ctx, call)
				if err != nil {
					yield(ModelEvent{}, err)
					return
				}
				req.Messages = append(req.Messages, Message{Role: "tool", Name: t.Name, CallID: call.ID, Content: event.Text})
				if !emit(event) {
					return
				}
			}
		}
	})}
}

func (t Tool) execute(ctx context.Context, call Call) (ModelEvent, error) {
	value, err := t.Run(ctx, json.RawMessage(call.Arguments))
	if err != nil {
		return ModelEvent{}, err
	}
	event := ModelEvent{Type: "tool_result", Call: &call}
	if result, ok := value.(ImageToolResult); ok {
		event.Images = result.Images
		value = map[string]int{"generated_images": len(result.Images)}
	}
	b, err := json.Marshal(value)
	event.Text = string(b)
	return event, err
}
