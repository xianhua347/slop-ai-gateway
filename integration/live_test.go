package integration_test

import (
	"context"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"os"
	"testing"
	"time"
)

// Opt-in tests use the configured upstreams and may incur charges.
func TestLiveText(t *testing.T) {
	if os.Getenv("SLOP_TEST_LIVE") != "1" {
		t.Skip("set SLOP_TEST_LIVE=1 to call upstreams")
	}
	for _, c := range []struct{ model, key string }{{"openai/gpt-4.1-mini", "OPENAI_API_KEY"}, {"openai-chat/gpt-4.1-mini", "OPENAI_API_KEY"}, {"qwen/qwen3.8-flash", "ALY_API_KEY"}, {"gemini/gemini-2.5-flash", "GEMINI_API_KEY"}} {
		t.Run(c.model, func(t *testing.T) {
			if os.Getenv(c.key) == "" && !(c.key == "ALY_API_KEY" && os.Getenv("DASHSCOPE_API_KEY") != "") {
				t.Fatalf("missing runtime binding %s", c.key)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			req := gateway.TextRequest{Model: c.model, Prompt: "Reply with just the word OK.", MaxTokens: 128}
			res, err := gateway.GenerateText(ctx, req)
			if err != nil || res.Text == "" {
				t.Fatalf("generation failed: %v", err)
			}
			t.Logf("input=%d output=%d", res.Usage.Input, res.Usage.Output)
			n := 0
			for part, err := range gateway.StreamText(ctx, req).Text() {
				if err != nil {
					t.Fatal(err)
				}
				n += len(part)
			}
			if n == 0 {
				t.Fatal("empty stream")
			}
		})
	}
}
func TestLiveImage(t *testing.T) {
	model := os.Getenv("SLOP_TEST_IMAGE_MODEL")
	if model == "" {
		t.Skip("set SLOP_TEST_IMAGE_MODEL to call an image model")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	images, err := gateway.GenerateImage(ctx, gateway.ImageRequest{Model: model, Prompt: "A single blue circle on a white background."})
	if err != nil || len(images) == 0 {
		t.Fatalf("image generation failed: %v", err)
	}
	t.Logf("received %d image(s)", len(images))
}
