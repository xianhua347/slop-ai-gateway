package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
)

// StepInput includes the preceding step's output and the bounded conversation.
type StepInput struct {
	Stream   bool
	Text     string
	Messages []Message
	Handoff  bool
}

type Step struct {
	Name    string
	Execute func(context.Context, StepInput) iter.Seq2[ModelEvent, error]
}

// Request builds a single agent's gateway request without mutating caller history.
func (a Agent) Request(prompt string, messages []Message) TextRequest {
	if a.Instructions != "" {
		messages = append([]Message{{Role: "system", Content: a.Instructions}}, messages...)
	}
	return TextRequest{Stream: a.Stream, OnEvent: a.OnEvent, Model: a.Model, Prompt: prompt, Messages: messages, Tools: a.Tools, MaxSteps: a.MaxSteps}
}

func (a Agent) AsStep() Step {
	return Step{Name: a.Name, Execute: func(ctx context.Context, in StepInput) iter.Seq2[ModelEvent, error] {
		msgs := in.Messages
		if in.Handoff {
			msgs = append(slices.Clone(msgs), Message{Role: "user", Content: fmt.Sprintf("Continue the preceding work as %s.", a.Name)})
		}
		req := a.Request("", msgs)
		req.Stream = in.Stream
		return TextEvents(ctx, req).Events()
	}}
}

// Chain executes steps in declaration order and commits history only on success.
type Chain struct {
	StreamOutput bool
	Steps        []Step
	Memory       Memory
	HistoryLimit int
	OnEvent      func(context.Context, Event)
}

func (c Chain) Stream(ctx context.Context, prompt string) iter.Seq2[Event, error] {
	return c.StreamSession(ctx, "", prompt)
}
func (c Chain) StreamSession(ctx context.Context, session, prompt string) iter.Seq2[Event, error] {
	return c.events(ctx, session, prompt, true)
}

func (c Chain) events(ctx context.Context, session, prompt string, live bool) iter.Seq2[Event, error] {
	return func(y func(Event, error) bool) {
		if len(c.Steps) == 0 || prompt == "" {
			y(Event{}, errors.New("steps and prompt required"))
			return
		}
		for _, step := range c.Steps {
			if step.Execute == nil {
				y(Event{}, fmt.Errorf("chain step %q has no handler", step.Name))
				return
			}
		}
		meta := MetadataFrom(ctx)
		key := Session{meta.TenantID, session}
		var state State
		if c.Memory != nil && session != "" {
			var err error
			state, err = c.Memory.Load(ctx, key)
			if err != nil {
				y(Event{}, err)
				return
			}
		}
		limit := c.HistoryLimit
		if limit <= 0 {
			limit = 32
		}
		history := append(slices.Clone(state.Messages), Message{Role: "user", Content: prompt})
		text := prompt
		for i, step := range c.Steps {
			if err := ctx.Err(); err != nil {
				y(Event{}, err)
				return
			}
			meta.AgentID = step.Name
			stepCtx := WithMetadata(ctx, meta)
			emit := func(e ModelEvent) bool {
				ev := Event{step.Name, e}
				if c.OnEvent != nil {
					c.OnEvent(stepCtx, ev)
				}
				return y(ev, nil)
			}
			if !emit(ModelEvent{Type: "agent_start"}) {
				return
			}
			input := StepInput{Stream: live, Text: text, Messages: slices.Clone(history[max(0, len(history)-limit):]), Handoff: i > 0}
			var reply strings.Builder
			for e, err := range step.Execute(stepCtx, input) {
				if err != nil {
					if c.OnEvent != nil {
						c.OnEvent(stepCtx, Event{step.Name, ModelEvent{Type: "agent_error"}})
					}
					y(Event{Agent: step.Name}, err)
					return
				}
				if e.Type == "step_start" {
					reply.Reset()
				}
				if e.Type == "text" {
					reply.WriteString(e.Text)
				}
				if !emit(e) {
					return
				}
			}
			text = reply.String()
			history = append(history, Message{Role: "assistant", Content: text})
			if !emit(ModelEvent{Type: "agent_end"}) {
				return
			}
		}
		if err := ctx.Err(); err != nil {
			y(Event{}, err)
			return
		}
		if c.Memory != nil && session != "" {
			if err := c.Memory.Save(ctx, key, state.Version, history[max(0, len(history)-limit):]); err != nil {
				y(Event{}, err)
				return
			}
		}
		y(Event{Event: ModelEvent{Type: "chain_done"}}, nil)
	}
}

// Run returns the final step's output and sums usage across the chain.
func (c Chain) Run(ctx context.Context, prompt string) (Result, error) {
	return c.RunSession(ctx, "", prompt)
}
func (c Chain) RunSession(ctx context.Context, session, prompt string) (Result, error) {
	var result Result
	for e, err := range c.events(ctx, session, prompt, c.StreamOutput) {
		if err != nil {
			return result, err
		}
		collect(&result, e.Event)
	}
	return result, nil
}

func collect(result *Result, e ModelEvent) {
	switch e.Type {
	case "agent_start", "step_start":
		result.Text = ""
		result.Calls = nil
	case "text":
		result.Text += e.Text
	case "usage":
		result.Usage.Input += e.Usage.Input
		result.Usage.Output += e.Usage.Output
	case "tool_result":
		result.Images = append(result.Images, e.Images...)
	case "tool_call":
		result.Calls = append(result.Calls, *e.Call)
	}
}
