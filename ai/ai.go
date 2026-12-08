// Package ai provides distinct constructors for tool-using agents, sequential
// chains, typed state graphs, conversations, and image generation on the same gateway.
package ai

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/xianhua347/slop-ai-gateway/agent"
)

type AgentConfig struct {
	Stream                    bool
	OnEvent                   func(context.Context, Event)
	Name, Model, Instructions string
	Tools                     []Tool
	MaxSteps                  int
}

// Agent is a reusable tool loop. A run keeps its intermediate messages locally.
type Agent struct{ spec agent.Agent }

// NewAgent constructs a tool-using text agent.
func NewAgent(cfg AgentConfig) (*Agent, error) {
	if cfg.Model == "" {
		return nil, errors.New("agent model required")
	}
	if cfg.Name == "" {
		cfg.Name = cfg.Model
	}
	if cfg.MaxSteps < 0 || cfg.MaxSteps > 64 {
		return nil, errors.New("agent MaxSteps must be between 0 and 64")
	}
	if cfg.MaxSteps == 0 && len(cfg.Tools) > 0 {
		cfg.MaxSteps = 8
	}
	seen := map[string]bool{}
	for _, t := range cfg.Tools {
		if t.Name == "" || t.Run == nil || seen[t.Name] {
			return nil, fmt.Errorf("invalid or duplicate tool %q", t.Name)
		}
		seen[t.Name] = true
	}
	cfg.Tools = slices.Clone(cfg.Tools)
	return &Agent{agent.Agent(cfg)}, nil
}

func (a *Agent) context(ctx context.Context) context.Context {
	meta := MetadataFrom(ctx)
	meta.AgentID = a.spec.Name
	return WithMetadata(ctx, meta)
}

func (a *Agent) Run(ctx context.Context, prompt string) (Result, error) {
	return GenerateText(a.context(ctx), a.spec.Request(prompt, nil))
}
func (a *Agent) Stream(ctx context.Context, prompt string) Stream {
	return StreamText(a.context(ctx), a.spec.Request(prompt, nil))
}
func RunObject[T any](ctx context.Context, a *Agent, prompt string) (T, error) {
	return GenerateObject[T](a.context(ctx), a.spec.Request(prompt, nil))
}

// ChainStep is an AgentConfig, an already built Agent, or a Transform.
type ChainStep interface{ chainStep() (agent.Step, error) }

func (cfg AgentConfig) chainStep() (agent.Step, error) {
	a, err := NewAgent(cfg)
	if err != nil {
		return agent.Step{}, err
	}
	return a.chainStep()
}
func (a *Agent) chainStep() (agent.Step, error) {
	if a == nil {
		return agent.Step{}, errors.New("nil agent")
	}
	return a.spec.AsStep(), nil
}

// Transform is a deterministic chain step. Run receives the previous output.
type Transform struct {
	Name string
	Run  func(context.Context, string) (string, error)
}

func (t Transform) chainStep() (agent.Step, error) {
	if t.Name == "" || t.Run == nil {
		return agent.Step{}, errors.New("transform requires a name and function")
	}
	return agent.Step{Name: t.Name, Execute: func(ctx context.Context, in agent.StepInput) iter.Seq2[Event, error] {
		return func(y func(Event, error) bool) {
			v, err := t.Run(ctx, in.Text)
			if err != nil {
				y(Event{}, err)
				return
			}
			y(Event{Type: "text", Text: v}, nil)
		}
	}}, nil
}

type Chain = agent.Chain
type ChainConfig struct {
	Stream       bool
	Steps        []ChainStep
	Memory       Memory
	HistoryLimit int
	OnEvent      func(context.Context, ChainEvent)
}

// NewChain constructs a sequential workflow from its declared steps.
func NewChain(cfg ChainConfig) (*Chain, error) {
	if len(cfg.Steps) == 0 || cfg.HistoryLimit < 0 {
		return nil, errors.New("chain requires steps and non-negative history limit")
	}
	c := &Chain{StreamOutput: cfg.Stream, Memory: cfg.Memory, HistoryLimit: cfg.HistoryLimit, OnEvent: cfg.OnEvent}
	for i, step := range cfg.Steps {
		if step == nil {
			return nil, fmt.Errorf("missing chain step %d", i+1)
		}
		s, err := step.chainStep()
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		c.Steps = append(c.Steps, s)
	}
	return c, nil
}
