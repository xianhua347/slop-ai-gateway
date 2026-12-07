package agent

import (
	"context"
	"errors"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"testing"
)

type echo struct{ requests []gateway.TextRequest }

func (e *echo) Text(ctx context.Context, r gateway.TextRequest, live bool, y func(gateway.Event) error) error {
	e.requests = append(e.requests, r)
	return y(gateway.Event{Type: "text", Text: gateway.MetadataFrom(ctx).AgentID})
}
func (e *echo) Image(context.Context, gateway.ImageRequest) ([]gateway.Image, error) {
	return nil, gateway.ErrCapability
}
func TestHandoffAndMemory(t *testing.T) {
	e := &echo{}
	m := &LocalMemory{}
	ctx := gateway.WithMetadata(gateway.WithClient(context.Background(), gateway.New(gateway.Config{Providers: map[string]gateway.Provider{"p": e}})), gateway.Metadata{TenantID: "a"})
	var log []string
	w := Workflow{Agents: []Agent{{Name: "author", Model: "p/m"}, {Name: "editor", Model: "p/m"}}, Memory: m, OnEvent: func(ctx context.Context, ev Event) { log = append(log, ev.Type) }}
	var events []string
	for ev, err := range w.Run(ctx, "s", "write") {
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, ev.Type)
	}
	if len(events) != 7 || len(log) != 6 || events[6] != "workflow_done" || e.requests[1].Messages[1].Content != "author" {
		t.Fatalf("%v %v", events, log)
	}
	s, _ := m.Load(ctx, Session{"a", "s"})
	if len(s.Messages) != 3 || s.Version != 1 {
		t.Fatal(s)
	}
	other, _ := m.Load(ctx, Session{"b", "s"})
	if len(other.Messages) != 0 {
		t.Fatal("tenant memory leaked")
	}
	if !errors.Is(m.Save(ctx, Session{"a", "s"}, 0, nil), ErrConflict) {
		t.Fatal("stale write")
	}
	for range w.Run(ctx, "s", "stop") {
		break
	}
	after, _ := m.Load(ctx, Session{"a", "s"})
	if after.Version != 1 {
		t.Fatal("cancel committed")
	}
}
