package ai

import (
	"context"
	"iter"

	"github.com/xianhua347/slop-ai-gateway/agent"
)

const End = agent.End

var ErrGraphStepLimit = agent.ErrGraphStepLimit

// GraphConfig declares each node alongside its outgoing transitions.
type GraphConfig[S any] struct {
	Stream   bool
	OnEvent  func(context.Context, Progress[S])
	Entry    string
	Nodes    map[string]Node[S]
	MaxSteps int
}
type Node[S any] struct {
	Run func(context.Context, *S) error
	// Next is the fallback after testing Branches. Empty terminates the run.
	Next     string
	Branches []Branch[S]
}
type Branch[S any] struct {
	When func(S) bool
	To   string
}

func NewGraph[S any](cfg GraphConfig[S]) (*Graph[S], error) {
	g := agent.NewGraph[S]()
	g.MaxSteps = cfg.MaxSteps
	g.StreamOutput = cfg.Stream
	if cfg.OnEvent != nil {
		g.OnEvent = func(ctx context.Context, p agent.Progress[S]) { cfg.OnEvent(ctx, Progress[S](p)) }
	}
	g.AddEdge(agent.Start, cfg.Entry)
	for name, n := range cfg.Nodes {
		g.AddNode(name, n.Run)
		for _, b := range n.Branches {
			g.AddConditionalEdge(name, b.To, b.When)
		}
		next := n.Next
		if next == "" {
			next = End
		}
		g.AddEdge(name, next)
	}
	plan, err := g.Compile()
	if err != nil {
		return nil, err
	}
	return &Graph[S]{plan: plan}, nil
}

// Progress is a checkpoint after a successful graph node.
type Progress[S any] agent.Progress[S]

// Graph uses the agent runtime's compiled routing plan.
type Graph[S any] struct{ plan *agent.CompiledGraph[S] }

func (g *Graph[S]) Run(ctx context.Context, state S) (S, error) {
	return g.plan.Run(ctx, state)
}
func (g *Graph[S]) Resume(ctx context.Context, checkpoint Progress[S]) (S, error) {
	return g.plan.Resume(ctx, agent.Progress[S](checkpoint))
}
func (g *Graph[S]) Stream(ctx context.Context, state S) iter.Seq2[Progress[S], error] {
	return func(yield func(Progress[S], error) bool) {
		for progress, err := range g.plan.Stream(ctx, state) {
			if !yield(Progress[S](progress), err) {
				return
			}
		}
	}
}
