package ai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/xianhua347/slop-ai-gateway/ai"
)

// Keep business code in this file dependent only on the public ai package.
func TestBusinessSDK(t *testing.T) {
	ctx := ai.WithMetadata(businessContext(), ai.Metadata{TenantID: "tenant", RequestID: "request"})
	var seen ai.Metadata
	writer, err := ai.NewAgent(ai.AgentConfig{Model: "writer", Stream: true, OnEvent: func(ctx context.Context, e ai.Event) {
		if e.Type == "text" {
			seen = ai.MetadataFrom(ctx)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stream ai.Stream = writer.Stream(ctx, "draft")
	var result ai.Result
	result, err = stream.Result()
	if err != nil || result.Text != "done" || seen != (ai.Metadata{TenantID: "tenant", RequestID: "request", AgentID: "writer"}) {
		t.Fatal(result, seen, err)
	}

	ctxDenied := ai.WithMetadata(ctx, ai.Metadata{TenantID: "other"})
	if _, err := writer.Run(ctxDenied, "draft"); !errors.Is(err, ai.ErrDenied) {
		t.Fatal("missing tenant denial", err)
	}

	var mem ai.Memory = &ai.LocalMemory{}
	chat, err := ai.NewChat(ai.ChatConfig{Model: "writer", Memory: mem})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chat.Send(ctx, "thread", "draft"); err != nil {
		t.Fatal(err)
	}
	var history []ai.Message
	history, err = chat.History(ctx, "thread")
	if err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	if _, err := ai.GenerateText(ctx, ai.TextRequest{Model: "writer", Messages: history}); err != nil {
		t.Fatal(err)
	}

	var last ai.ChainEvent
	chain, err := ai.NewChain(ai.ChainConfig{Steps: []ai.ChainStep{writer}, OnEvent: func(_ context.Context, e ai.ChainEvent) { last = e }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chain.Run(ctx, "draft"); err != nil || last.Type != "agent_end" {
		t.Fatal(last, err)
	}

	var checkpoint ai.Progress[int]
	graph, err := ai.NewGraph(ai.GraphConfig[int]{Entry: "advance", Stream: true, OnEvent: func(_ context.Context, p ai.Progress[int]) { checkpoint = p }, Nodes: map[string]ai.Node[int]{
		"advance": {Run: func(_ context.Context, s *int) error { *s++; return nil }},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := graph.Run(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if state, err := graph.Resume(ctx, checkpoint); err != nil || state != 1 {
		t.Fatal(state, err)
	}

	var imageEvent ai.ImageEvent
	img, err := ai.NewImage(ai.ImageConfig{Model: "cover", Stream: true, OnEvent: func(_ context.Context, e ai.ImageEvent) { imageEvent = e }})
	if err != nil {
		t.Fatal(err)
	}
	var images []ai.GeneratedImage
	images, err = img.Generate(ctx, "cover")
	if err != nil || len(images) != 1 || imageEvent.Type != ai.ImageCompleted || images[0] != imageEvent.Image {
		t.Fatal(images, imageEvent, err)
	}
	if _, err := ai.NewAgent(ai.AgentConfig{Model: "writer", Tools: []ai.Tool{img.Tool()}}); err != nil {
		t.Fatal(err)
	}
}
