package ai_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xianhua347/slop-ai-gateway/agent"
	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

type textModel func(context.Context, gateway.TextRequest, bool, func(gateway.Event) error) error

func (m textModel) Text(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
	return m(ctx, r, live, emit)
}
func (textModel) Image(context.Context, gateway.ImageRequest) ([]gateway.Image, error) {
	return nil, gateway.ErrCapability
}
func modelContext(m textModel) context.Context {
	c := gateway.New(gateway.Config{CacheTTL: time.Minute, Providers: map[string]gateway.Provider{"fixture": m}})
	return gateway.WithMetadata(gateway.WithClient(context.Background(), c), gateway.Metadata{TenantID: "a", RequestID: "req"})
}

func TestAgentToolLoop(t *testing.T) {
	type args struct {
		Task string `json:"task"`
	}
	added := 0
	todo, err := ai.NewTool("todo", "add a task", func(ctx context.Context, a args) (string, error) {
		if a.Task != "review" || gateway.MetadataFrom(ctx).TenantID != "a" {
			t.Fatal("wrong tool input or tenant")
		}
		added++
		return "saved", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	bot, err := ai.NewAgent(ai.AgentConfig{Name: "assistant", Model: "fixture/text", Instructions: "use todo", Tools: []ai.Tool{todo}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	ctx := modelContext(func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		calls++
		meta := gateway.MetadataFrom(ctx)
		if meta.AgentID != "assistant" || meta.RequestID != "req" || r.Messages[0].Role != "system" {
			t.Fatal(meta, r.Messages)
		}
		last := r.Messages[len(r.Messages)-1]
		if last.Role == "tool" {
			if last.CallID != "t1" {
				t.Fatal(last)
			}
			return emit(gateway.Event{Type: "text", Text: "done"})
		}
		return emit(gateway.Event{Type: "tool_call", Call: &gateway.Call{ID: "t1", Name: "todo", Arguments: `{"task":"review"}`}})
	})
	r, err := bot.Run(ctx, "remember")
	if err != nil || r.Text != "done" || added != 1 || calls != 2 {
		t.Fatal(r, err, added, calls)
	}
	var kinds []string
	for e, err := range bot.Stream(ctx, "remember").Events() {
		if err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, e.Type)
	}
	if strings.Join(kinds, ",") != "tool_call,tool_result,step_start,text" || added != 2 {
		t.Fatal(kinds, added)
	}
	type answer struct {
		Count int `json:"count"`
	}
	objCtx := modelContext(func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		if r.Schema == nil {
			t.Fatal("schema missing")
		}
		return emit(gateway.Event{Type: "text", Text: `{"count":2}`})
	})
	v, err := ai.RunObject[answer](objCtx, bot, "count")
	if err != nil || v.Count != 2 {
		t.Fatal(v, err)
	}
}

func TestChainDeclaration(t *testing.T) {
	mem := &agent.LocalMemory{}
	var lifecycle []string
	cfg := ai.ChainConfig{Memory: mem, Steps: []ai.ChainStep{
		ai.Transform{Name: "trim", Run: func(ctx context.Context, s string) (string, error) { return strings.TrimSpace(s), nil }},
		ai.AgentConfig{Name: "writer", Model: "fixture/text"},
		ai.Transform{Name: "publish", Run: func(ctx context.Context, s string) (string, error) { return "[" + s + "]", nil }},
	}, OnEvent: func(ctx context.Context, e agent.Event) {
		if e.Type == "agent_end" {
			lifecycle = append(lifecycle, e.Agent)
		}
	}}
	c, err := ai.NewChain(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := modelContext(func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		if live || r.Messages[len(r.Messages)-2].Content != "hello" {
			t.Fatal(r.Messages)
		}
		if err := emit(gateway.Event{Type: "usage", Usage: &gateway.Usage{Input: 5, Output: 1}}); err != nil {
			return err
		}
		return emit(gateway.Event{Type: "text", Text: "draft"})
	})
	v, err := c.RunSession(ctx, "s", " hello ")
	if err != nil || v.Text != "[draft]" || v.Usage.Input != 5 || strings.Join(lifecycle, ",") != "trim,writer,publish" {
		t.Fatal(v, err, lifecycle)
	}
	st, err := mem.Load(ctx, agent.Session{Tenant: "a", ID: "s"})
	if err != nil || st.Version != 1 || len(st.Messages) != 4 {
		t.Fatal(st, err)
	}
	fail := errors.New("invalid input")
	bad, err := ai.NewChain(ai.ChainConfig{Memory: mem, Steps: []ai.ChainStep{ai.Transform{Name: "check", Run: func(context.Context, string) (string, error) { return "", fail }}, cfg.Steps[1]}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.RunSession(ctx, "s", "again"); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	st, _ = mem.Load(ctx, agent.Session{Tenant: "a", ID: "s"})
	if st.Version != 1 {
		t.Fatal("partial commit")
	}
}

func TestGraphResumeAndLimit(t *testing.T) {
	cfg := ai.GraphConfig[int]{Entry: "edit", MaxSteps: 4, Nodes: map[string]ai.Node[int]{
		"edit":  {Run: func(ctx context.Context, s *int) error { *s++; return nil }, Next: "check"},
		"check": {Run: func(context.Context, *int) error { return nil }, Next: "edit", Branches: []ai.Branch[int]{{When: func(s int) bool { return s == 2 }, To: ai.End}}},
	}}
	g, err := ai.NewGraph(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint ai.Progress[int]
	for p, err := range g.Stream(context.Background(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		checkpoint = p
		break
	}
	if checkpoint.Node != "edit" || checkpoint.Next != "check" || checkpoint.Steps != 1 || checkpoint.State != 1 {
		t.Fatal(checkpoint)
	}
	result, err := g.Resume(context.Background(), checkpoint)
	if err != nil || result != 2 {
		t.Fatal(result, err)
	}
	checkpoint.Steps = 4
	if _, err := g.Resume(context.Background(), checkpoint); !errors.Is(err, ai.ErrGraphStepLimit) {
		t.Fatal(err)
	}
	cfg.Nodes["check"] = ai.Node[int]{Next: "missing"}
	if _, err := ai.NewGraph(cfg); err == nil {
		t.Fatal("accepted invalid graph")
	}
}

func TestChatHistory(t *testing.T) {
	c, err := ai.NewChat(ai.ChatConfig{Model: "fixture/text", Instructions: "concise", HistoryLimit: 2})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	ctx := modelContext(func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		count++
		if r.Messages[0].Content != "concise" || len(r.Messages) > 4 {
			t.Fatal(r.Messages)
		}
		return emit(gateway.Event{Type: "text", Text: fmt.Sprint(count)})
	})
	if _, err := c.Regenerate(ctx, "thread"); err == nil {
		t.Fatal("regenerated empty session")
	}
	if _, err := c.Send(ctx, "thread", "one"); err != nil {
		t.Fatal(err)
	}
	for _, err := range c.Stream(ctx, "thread", "aborted") {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if _, err := c.Send(ctx, "thread", "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Regenerate(ctx, "thread"); err != nil {
		t.Fatal(err)
	}
	for _, err := range c.StreamRegenerate(ctx, "thread") {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range c.Stream(ctx, "thread", "three") {
		if err != nil {
			t.Fatal(err)
		}
	}
	history, err := c.History(ctx, "thread")
	if err != nil || len(history) != 4 || history[0].Content != "two" || history[1].Content != "5" || history[2].Content != "three" || history[3].Content != "6" {
		t.Fatal(history, err)
	}
	other := gateway.WithMetadata(ctx, gateway.Metadata{TenantID: "b"})
	if msgs, _ := c.History(other, "thread"); len(msgs) != 0 {
		t.Fatal("tenant leak")
	}
	if err := c.Reset(ctx, "thread"); err != nil {
		t.Fatal(err)
	}
	if msgs, _ := c.History(ctx, "thread"); len(msgs) != 0 {
		t.Fatal("reset failed")
	}
}

func TestChatConcurrentSend(t *testing.T) {
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	ctx := modelContext(func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		ready <- struct{}{}
		<-release
		return emit(gateway.Event{Type: "text", Text: "ok"})
	})
	c, err := ai.NewChat(ai.ChatConfig{Model: "fixture/text"})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, q := range []string{"one", "two"} {
		go func() { _, err := c.Send(ctx, "s", q); results <- err }()
	}
	<-ready
	<-ready
	close(release)
	conflicts := 0
	for range 2 {
		err := <-results
		if errors.Is(err, agent.ErrConflict) {
			conflicts++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	h, _ := c.History(ctx, "s")
	if conflicts != 1 || len(h) != 2 {
		t.Fatal(conflicts, h)
	}
}

func TestInvalidDefinitions(t *testing.T) {
	if _, err := ai.NewAgent(ai.AgentConfig{}); err == nil {
		t.Fatal("missing model")
	}
	if _, err := ai.NewChain(ai.ChainConfig{}); err == nil {
		t.Fatal("empty chain")
	}
	if _, err := ai.NewChain(ai.ChainConfig{Steps: []ai.ChainStep{ai.Transform{Name: "broken"}}}); err == nil {
		t.Fatal("missing transform")
	}
	if _, err := ai.NewChat(ai.ChatConfig{Model: "fixture/m", HistoryLimit: -1}); err == nil {
		t.Fatal("negative limit")
	}
}
