package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

type imageProvider struct {
	textModel
	requests []gateway.ImageRequest
	meta     []gateway.Metadata
	images   []gateway.Image
}

func (p *imageProvider) Image(ctx context.Context, req gateway.ImageRequest) ([]gateway.Image, error) {
	p.requests = append(p.requests, req)
	p.meta = append(p.meta, gateway.MetadataFrom(ctx))
	return p.images, nil
}

func TestImageGeneratorAndTool(t *testing.T) {
	p := &imageProvider{images: []gateway.Image{{URL: "https://example.org/cover.png"}, {Base64: "eA==", MIME: "image/png"}}}
	p.textModel = func(ctx context.Context, r gateway.TextRequest, live bool, emit func(gateway.Event) error) error {
		last := r.Messages[len(r.Messages)-1]
		if last.Role == "tool" {
			if last.Content != `{"generated_images":2}` || last.CallID != "cover" {
				t.Fatalf("unexpected model feedback: %v", last)
			}
			return emit(gateway.Event{Type: "text", Text: "done"})
		}
		if len(r.Tools) != 1 || r.Tools[0].Name != "generate_image" {
			t.Fatalf("unexpected tools: %v", r.Tools)
		}
		return emit(gateway.Event{Type: "tool_call", Call: &gateway.Call{ID: "cover", Name: "generate_image", Arguments: `{"prompt":"cover art"}`}})
	}
	client := gateway.New(gateway.Config{
		Providers: map[string]gateway.Provider{"test": p},
		Aliases:   map[string]string{"cover-model": "test/painter"},
		Tenants:   map[string]gateway.Policy{"design": {Models: []string{"test/text", "test/painter"}}, "writer": {Models: []string{"test/text"}}},
	})
	meta := gateway.Metadata{TenantID: "design", RequestID: "request"}
	ctx := gateway.WithMetadata(gateway.WithClient(context.Background(), client), meta)
	img, err := ai.NewImage(ai.ImageConfig{Model: "cover-model", Size: "1024x1024"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := img.Generate(ctx, "cover art")
	if err != nil || !slices.Equal(got, p.images) {
		t.Fatalf("generate: %v, %v", got, err)
	}

	artist, err := ai.NewAgent(ai.AgentConfig{Name: "artist", Model: "test/text", Tools: []ai.Tool{img.Tool()}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := artist.Run(ctx, "draw")
	if err != nil || result.Text != "done" || !slices.Equal(result.Images, p.images) {
		t.Fatalf("run: %v, %v", result, err)
	}
	var streamed []gateway.Image
	for event, err := range artist.Stream(ctx, "draw").Events() {
		if err != nil {
			t.Fatal(err)
		}
		if event.Type == "tool_result" {
			streamed = append(streamed, event.Images...)
		}
	}
	if !slices.Equal(streamed, p.images) {
		t.Fatal("missing streamed images")
	}

	chain, err := ai.NewChain(ai.ChainConfig{Steps: []ai.ChainStep{artist}})
	if err != nil {
		t.Fatal(err)
	}
	result, err = chain.Run(ctx, "draw")
	if err != nil || !slices.Equal(result.Images, p.images) {
		t.Fatalf("chain: %v, %v", result, err)
	}
	if len(p.requests) != 4 {
		t.Fatal(p.requests)
	}
	for i, req := range p.requests {
		wantMeta := meta
		if i > 0 {
			wantMeta.AgentID = "artist"
		}
		if req != (gateway.ImageRequest{Model: "painter", Prompt: "cover art", Size: "1024x1024"}) || p.meta[i] != wantMeta {
			t.Fatal(req, p.meta[i])
		}
	}
	if _, err := artist.Run(gateway.WithMetadata(ctx, gateway.Metadata{TenantID: "writer"}), "draw"); !errors.Is(err, gateway.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := img.Tool().Run(ctx, json.RawMessage(`{"prompt":"cover art","model":"test/other"}`)); err == nil {
		t.Fatal("tool accepted model override")
	}
	if _, err := img.Generate(ctx, " "); !errors.Is(err, gateway.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ai.NewImage(ai.ImageConfig{}); !errors.Is(err, gateway.ErrInvalid) {
		t.Fatal(err)
	}
	if len(p.requests) != 4 {
		t.Fatal("invalid or denied calls reached image provider")
	}
}

// The host binds its configured gateway before handing the context to business code.
func businessContext() context.Context {
	p := &imageProvider{images: []gateway.Image{{URL: "https://example.org/cover.png"}}}
	p.textModel = func(_ context.Context, _ gateway.TextRequest, _ bool, emit func(gateway.Event) error) error {
		return emit(gateway.Event{Type: "text", Text: "done"})
	}
	return gateway.WithClient(context.Background(), gateway.New(gateway.Config{
		Providers: map[string]gateway.Provider{"test": p},
		Aliases:   map[string]string{"writer": "test/text", "cover": "test/image"},
		Tenants:   map[string]gateway.Policy{"tenant": {Models: []string{"test/text", "test/image"}}},
	}))
}
