package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/xianhua347/slop-ai-gateway/ai"
	"github.com/xianhua347/slop-ai-gateway/gateway"
)

func TestImageStreamingTransport(t *testing.T) {
	for _, mode := range []string{"buffered", "complete", "truncated", "stop"} {
		t.Run(mode, func(t *testing.T) {
			release := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Stream  bool
					Partial int `json:"partial_images"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if mode == "buffered" {
					if body.Stream {
						t.Error("unexpected stream")
					}
					fmt.Fprint(w, `{"data":[{"b64_json":"Zg=="}]}`)
					return
				}
				if !body.Stream || body.Partial < 1 || r.Header.Get("Accept") != "text/event-stream" {
					t.Error("missing native streaming request")
				}
				fmt.Fprint(w, "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"cA==\"}\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				if mode == "complete" {
					fmt.Fprint(w, "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"Zg==\",\"output_format\":\"png\"}\n\n")
				}
			}))
			defer up.Close()
			var obs []gateway.Observation
			client := gateway.New(gateway.Config{Providers: map[string]gateway.Provider{"p": &gateway.HTTPProvider{Protocol: gateway.Responses, BaseURL: up.URL}},
				Tenants: map[string]gateway.Policy{"tenant": {Models: []string{"p/gpt-image-1"}, USDPerImage: 1}}, Observe: func(o gateway.Observation) { obs = append(obs, o) }})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ctx = gateway.WithClient(gateway.WithMetadata(ctx, gateway.Metadata{TenantID: "tenant"}), client)
			var seen []string
			img, err := ai.NewImage(ai.ImageConfig{Model: "p/gpt-image-1", Stream: mode != "buffered", OnEvent: func(_ context.Context, e gateway.ImageEvent) {
				seen = append(seen, e.Type)
				if e.Type == gateway.ImagePreview && mode != "stop" {
					close(release)
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "stop":
				for e, err := range img.Stream(ctx, "draw") {
					if err != nil || e.Type != gateway.ImagePreview {
						t.Fatal(e, err)
					}
					break
				}
			case "truncated":
				if _, err := img.Generate(ctx, "draw"); err == nil || errors.Is(err, context.DeadlineExceeded) || !slices.Equal(seen, []string{gateway.ImagePreview}) {
					t.Fatal(err, seen)
				}
			default:
				images, err := img.Generate(ctx, "draw")
				if err != nil || len(images) != 1 || images[0].Base64 != "Zg==" {
					t.Fatal(images, err)
				}
				if mode == "complete" && !slices.Equal(seen, []string{gateway.ImagePreview, gateway.ImageCompleted}) || mode == "buffered" && len(seen) != 0 {
					t.Fatal(seen)
				}
			}
			if len(obs) != 1 || obs[0].EstimatedUSD != 1 {
				t.Fatalf("expected one billed image request: %+v", obs)
			}
		})
	}
}
