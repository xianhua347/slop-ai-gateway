package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
)

// Start and End are reserved endpoints. Connect Start to the first node.
const (
	Start = "__start__"
	End   = "__end__"
)

// ErrGraphStepLimit means another node was needed after exhausting MaxSteps.
var ErrGraphStepLimit = errors.New("graph step limit reached")

// Node updates the state of one run. It may call the gateway using ctx.
type Node[S any] func(ctx context.Context, state *S) error

type edge[S any] struct {
	to   string
	when func(S) bool
}

// Graph defines a sequential state machine. Build it once, then Compile.
type Graph[S any] struct {
	StreamOutput bool
	OnEvent      func(context.Context, Progress[S])
	// MaxSteps counts node invocations, including revisits. Zero uses 64.
	MaxSteps int
	nodes    map[string]Node[S]
	edges    map[string][]edge[S]
	err      error
}

func NewGraph[S any]() *Graph[S] {
	return &Graph[S]{}
}

// AddNode registers a unique name. Compile reports declaration errors.
func (g *Graph[S]) AddNode(name string, run Node[S]) *Graph[S] {
	if g.err != nil {
		return g
	}
	if strings.TrimSpace(name) == "" || name == Start || name == End || run == nil {
		g.err = fmt.Errorf("invalid graph node %q: expected a name and handler", name)
		return g
	}
	if g.nodes == nil {
		g.nodes = make(map[string]Node[S])
	}
	if _, exists := g.nodes[name]; exists {
		g.err = fmt.Errorf("duplicate graph node %q", name)
		return g
	}
	g.nodes[name] = run
	return g
}

// AddEdge sets the default destination when no condition matches.
func (g *Graph[S]) AddEdge(from, to string) *Graph[S] {
	return g.addEdge(from, edge[S]{to: to})
}

// AddConditionalEdge selects the destination when the predicate matches the updated state.
// Conditions from the same node are evaluated in declaration order.
func (g *Graph[S]) AddConditionalEdge(from, to string, when func(S) bool) *Graph[S] {
	if when == nil && g.err == nil {
		g.err = fmt.Errorf("nil condition on edge %q -> %q", from, to)
	}
	return g.addEdge(from, edge[S]{to: to, when: when})
}

func (g *Graph[S]) addEdge(from string, e edge[S]) *Graph[S] {
	if g.edges == nil {
		g.edges = make(map[string][]edge[S])
	}
	g.edges[from] = append(g.edges[from], e)
	return g
}

type graphNode[S any] struct {
	run        Node[S]
	conditions []edge[S]
	fallback   string
}

// CompiledGraph is an immutable routing plan. Concurrent runs must supply
// independent mutable state and concurrency-safe handlers.
type CompiledGraph[S any] struct {
	streamOutput bool
	onEvent      func(context.Context, Progress[S])
	entry        string
	nodes        map[string]graphNode[S]
	maxSteps     int
}

// Compile validates names, the entry point, default routes and reachability,
// and takes a snapshot of the definition. Cycles and self-loops are allowed.
func (g *Graph[S]) Compile() (*CompiledGraph[S], error) {
	if g.err != nil {
		return nil, g.err
	}
	maxSteps := g.MaxSteps
	if maxSteps < 0 {
		return nil, errors.New("graph MaxSteps must be non-negative")
	}
	if maxSteps == 0 {
		maxSteps = 64
	}
	start := g.edges[Start]
	if len(start) != 1 || start[0].when != nil || g.nodes[start[0].to] == nil {
		return nil, errors.New("connect Start to exactly one registered node with AddEdge")
	}
	plan := &CompiledGraph[S]{streamOutput: g.StreamOutput, onEvent: g.OnEvent, entry: start[0].to, nodes: make(map[string]graphNode[S], len(g.nodes)), maxSteps: maxSteps}
	for from := range g.edges {
		if from != Start && g.nodes[from] == nil {
			return nil, fmt.Errorf("invalid graph edge source %q", from)
		}
	}
	for name, run := range g.nodes {
		n := graphNode[S]{run: run}
		for _, e := range g.edges[name] {
			if e.to != End && g.nodes[e.to] == nil {
				return nil, fmt.Errorf("edge from %q has invalid destination %q", name, e.to)
			}
			if e.when != nil {
				n.conditions = append(n.conditions, e)
				continue
			}
			if n.fallback != "" {
				return nil, fmt.Errorf("node %q has multiple default edges", name)
			}
			n.fallback = e.to
		}
		if n.fallback == "" {
			return nil, fmt.Errorf("node %q needs a default edge (use End to finish)", name)
		}
		plan.nodes[name] = n
	}
	seen := make(map[string]bool)
	queue := []string{plan.entry}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] || name == End {
			continue
		}
		seen[name] = true
		for _, e := range g.edges[name] {
			queue = append(queue, e.to)
		}
	}
	for name := range g.nodes {
		if !seen[name] {
			return nil, fmt.Errorf("graph node %q is unreachable from Start", name)
		}
	}
	return plan, nil
}

// Progress describes one completed node. Next is already selected, so Resume
// need not repeat a node or re-evaluate a condition. Copy reference fields in
// State before retaining a snapshot across subsequent mutations.
type Progress[S any] struct {
	Node  string
	Next  string
	Steps int
	State S
}

func (g *CompiledGraph[S]) Stream(ctx context.Context, initial S) iter.Seq2[Progress[S], error] {
	return func(y func(Progress[S], error) bool) {
		last, err := g.walk(ctx, Progress[S]{Next: g.entry, State: initial}, true, y)
		if err != nil {
			y(last, err)
		}
	}
}

// Run returns the latest state even on error.
func (g *CompiledGraph[S]) Run(ctx context.Context, initial S) (S, error) {
	return g.Resume(ctx, Progress[S]{Next: g.entry, State: initial})
}

// Resume continues a successful Stream checkpoint on the same graph. Steps
// already used count toward the original limit. The caller owns persistence.
func (g *CompiledGraph[S]) Resume(ctx context.Context, checkpoint Progress[S]) (S, error) {
	p, err := g.walk(ctx, checkpoint, g.streamOutput, nil)
	return p.State, err
}

func (g *CompiledGraph[S]) walk(ctx context.Context, p Progress[S], live bool, emit func(Progress[S], error) bool) (Progress[S], error) {
	if p.Steps < 0 || p.Steps > g.maxSteps {
		return p, errors.New("invalid checkpoint step count")
	}
	for p.Next != End {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		name := p.Next
		n, ok := g.nodes[name]
		if !ok {
			return p, fmt.Errorf("unknown graph node %q", name)
		}
		if p.Steps == g.maxSteps {
			return p, fmt.Errorf("%w (%d), next node %q", ErrGraphStepLimit, g.maxSteps, name)
		}
		meta := MetadataFrom(ctx)
		meta.AgentID = name
		if err := n.run(WithMetadata(ctx, meta), &p.State); err != nil {
			return p, fmt.Errorf("graph node %q: %w", name, err)
		}
		if err := ctx.Err(); err != nil {
			return p, err
		}
		p.Steps++
		p.Node = name
		p.Next = n.fallback
		for _, e := range n.conditions {
			if e.when(p.State) {
				p.Next = e.to
				break
			}
		}
		if live && g.onEvent != nil {
			g.onEvent(ctx, p)
		}
		if emit != nil && !emit(p, nil) {
			return p, nil
		}
	}
	return p, ctx.Err()
}
