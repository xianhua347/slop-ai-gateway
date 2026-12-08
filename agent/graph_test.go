package agent_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

func ExampleGraph() {
	type Draft struct {
		Round    int
		Text     string
		Approved bool
	}
	g := agent.NewGraph[Draft]()
	g.MaxSteps = 4
	g.AddNode("write", func(ctx context.Context, s *Draft) error {
		s.Round++
		s.Text = fmt.Sprintf("draft %d", s.Round)
		return nil
	})
	g.AddNode("review", func(ctx context.Context, s *Draft) error {
		s.Approved = s.Round >= 2
		return nil
	})
	g.AddEdge(agent.Start, "write")
	g.AddEdge("write", "review")
	g.AddConditionalEdge("review", agent.End, func(s Draft) bool { return s.Approved })
	g.AddEdge("review", "write")

	plan, err := g.Compile()
	if err != nil {
		panic(err)
	}
	result, err := plan.Run(context.Background(), Draft{})
	fmt.Println(result.Text, result.Approved, err)
	// Output: draft 2 true <nil>
}

func noop(context.Context, *int) error { return nil }

func TestGraphCompile(t *testing.T) {
	valid := func() *agent.Graph[int] {
		return agent.NewGraph[int]().AddNode("a", noop).AddEdge(agent.Start, "a").AddEdge("a", agent.End)
	}
	for name, g := range map[string]*agent.Graph[int]{
		"no start":          agent.NewGraph[int](),
		"duplicate node":    valid().AddNode("a", noop),
		"reserved name":     valid().AddNode(agent.Start, noop),
		"nil handler":       valid().AddNode("b", nil),
		"nil predicate":     valid().AddConditionalEdge("a", agent.End, nil),
		"unreachable":       valid().AddNode("b", noop).AddEdge("b", agent.End),
		"unknown target":    valid().AddConditionalEdge("a", "missing", func(int) bool { return true }),
		"unknown source":    valid().AddEdge("missing", agent.End),
		"edge from end":     valid().AddEdge(agent.End, "a"),
		"duplicate default": valid().AddEdge("a", "a"),
		"two starts":        valid().AddEdge(agent.Start, "a"),
		"conditional start": agent.NewGraph[int]().AddNode("a", noop).AddConditionalEdge(agent.Start, "a", func(int) bool { return true }),
		"missing fallback":  agent.NewGraph[int]().AddNode("a", noop).AddEdge(agent.Start, "a").AddConditionalEdge("a", agent.End, func(int) bool { return true }),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := g.Compile(); err == nil {
				t.Fatal("accepted invalid graph")
			}
		})
	}
}

func TestGraphBoundAndSnapshot(t *testing.T) {
	g := agent.NewGraph[int]()
	g.MaxSteps = 2
	g.AddNode("repeat", func(ctx context.Context, n *int) error {
		meta := gateway.MetadataFrom(ctx)
		if meta.TenantID != "tenant" || meta.RequestID != "request" || meta.AgentID != "repeat" {
			t.Fatalf("metadata: %+v", meta)
		}
		*n += 1
		return nil
	}).AddEdge(agent.Start, "repeat").AddEdge("repeat", "repeat")
	p, err := g.Compile()
	if err != nil {
		t.Fatal(err)
	}
	g.MaxSteps = 1
	g.AddConditionalEdge("repeat", agent.End, func(int) bool { return true })
	ctx := gateway.WithMetadata(context.Background(), gateway.Metadata{TenantID: "tenant", RequestID: "request"})
	for range 2 {
		n, err := p.Run(ctx, 0)
		if n != 2 || !errors.Is(err, agent.ErrGraphStepLimit) {
			t.Fatalf("got %d, %v", n, err)
		}
	}
}

func TestGraphConditionPriority(t *testing.T) {
	g := agent.NewGraph[int]()
	g.AddNode("a", noop).AddEdge(agent.Start, "a").AddEdge("a", "fallback")
	for i, name := range []string{"first", "second", "fallback"} {
		g.AddNode(name, func(ctx context.Context, s *int) error { *s = i + 1; return nil }).AddEdge(name, agent.End)
	}
	g.AddConditionalEdge("a", "first", func(v int) bool { return v >= 10 })
	g.AddConditionalEdge("a", "second", func(v int) bool { return v >= 5 })
	p, err := g.Compile()
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[int]int{10: 1, 5: 2, 0: 3} {
		got, err := p.Run(context.Background(), input)
		if got != want || err != nil {
			t.Fatalf("input %d: %d, %v", input, got, err)
		}
	}
}

func TestGraphStopsOnErrorOrCancellation(t *testing.T) {
	failure := errors.New("review unavailable")
	for _, cancelRun := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		g := agent.NewGraph[int]().AddNode("review", func(ctx context.Context, n *int) error {
			*n = 1
			if cancelRun {
				cancel()
				return nil
			}
			return failure
		}).AddEdge(agent.Start, "review").AddEdge("review", agent.End)
		p, err := g.Compile()
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.Run(ctx, 0)
		if got != 1 {
			t.Fatal(got)
		}
		if cancelRun && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if !cancelRun && (!errors.Is(err, failure) || !strings.Contains(err.Error(), "review")) {
			t.Fatal(err)
		}
		cancel()
		got, err = p.Run(ctx, 0)
		if got != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("already canceled: %d, %v", got, err)
		}
	}
}
