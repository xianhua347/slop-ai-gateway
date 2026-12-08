package ai_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

func TestConfiguredStreaming(t *testing.T) {
	for _, live := range []bool{false, true} {
		t.Run(fmt.Sprint(live), func(t *testing.T) {
			var observed, calls int
			onText := func(_ context.Context, e gateway.Event) {
				if e.Type == "text" {
					observed++
				}
			}
			ctx := modelContext(func(_ context.Context, r gateway.TextRequest, stream bool, emit func(gateway.Event) error) error {
				calls++
				if stream != live {
					t.Fatalf("upstream stream=%v, want %v", stream, live)
				}
				return emit(gateway.Event{Type: "text", Text: "ok"})
			})
			bot, err := ai.NewAgent(ai.AgentConfig{Model: "fixture/a", Stream: live, OnEvent: onText})
			if err != nil {
				t.Fatal(err)
			}
			a, err := bot.Run(ctx, "one")
			if err != nil || a.Text != "ok" {
				t.Fatal(a, err)
			}
			chat, err := ai.NewChat(ai.ChatConfig{Model: "fixture/c", Stream: live, OnEvent: onText})
			if err != nil {
				t.Fatal(err)
			}
			c, err := chat.Send(ctx, "session", "two")
			if err != nil || c.Text != "ok" {
				t.Fatal(c, err)
			}
			if _, err = chat.Regenerate(ctx, "session"); err != nil {
				t.Fatal(err)
			}
			var stepEvents int
			chain, err := ai.NewChain(ai.ChainConfig{Stream: live, Steps: []ai.ChainStep{bot}, OnEvent: func(_ context.Context, e agent.Event) {
				if e.Type == "text" {
					stepEvents++
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := chain.Run(ctx, "three")
			if err != nil || result.Text != "ok" || calls != 4 || stepEvents != 1 {
				t.Fatal(result, err, calls, stepEvents)
			}
			want := 0
			if live {
				want = 4
			}
			if observed != want {
				t.Fatalf("observed %d text events, want %d", observed, want)
			}

			var nodes []int
			graph, err := ai.NewGraph(ai.GraphConfig[int]{Stream: live, Entry: "add", Nodes: map[string]ai.Node[int]{
				"add": {Run: func(_ context.Context, s *int) error { *s++; return nil }, Next: "add", Branches: []ai.Branch[int]{{When: func(s int) bool { return s == 2 }, To: ai.End}}},
			}, OnEvent: func(_ context.Context, p ai.Progress[int]) { nodes = append(nodes, p.State) }})
			if err != nil {
				t.Fatal(err)
			}
			state, err := graph.Run(ctx, 0)
			if err != nil || state != 2 || (live && (len(nodes) != 2 || nodes[0] != 1 || nodes[1] != 2)) || (!live && len(nodes) != 0) {
				t.Fatal(state, err, nodes)
			}
		})
	}
}
