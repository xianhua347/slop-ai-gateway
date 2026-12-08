package ai

import (
	"context"
	"fmt"
	"iter"
	"strings"

	"github.com/xianhua347/slop-ai-gateway/gateway"
)

// ImageConfig selects a gateway image model or alias and its provider-specific size.
type ImageConfig struct {
	Stream  bool
	OnEvent func(context.Context, ImageEvent)
	Model   string
	Size    string
}

type Image struct {
	cfg  ImageConfig
	tool Tool
}

// NewImage constructs a generator and its default generate_image tool.
func NewImage(cfg ImageConfig) (*Image, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("%w: image model required", ErrInvalid)
	}
	img := &Image{cfg: cfg}
	type input struct {
		Prompt string `json:"prompt" description:"A description of the image to generate."`
	}
	tool, err := NewTool("generate_image", "Generate images from a text prompt and deliver them to the caller.", func(ctx context.Context, in input) (ImageToolResult, error) {
		images, err := img.Generate(ctx, in.Prompt)
		return ImageToolResult{Images: images}, err
	})
	if err != nil {
		return nil, err
	}
	img.tool = tool
	return img, nil
}

// Generate returns images in the upstream format, with the caller's gateway policies.
func (img *Image) Generate(ctx context.Context, prompt string) ([]GeneratedImage, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("%w: image prompt required", ErrInvalid)
	}
	if img.cfg.Stream {
		var images []GeneratedImage
		for event, err := range img.Stream(ctx, prompt) {
			if err != nil {
				return nil, err
			}
			if event.Type == ImageCompleted {
				images = append(images, event.Image)
			}
		}
		return images, nil
	}
	return gateway.GenerateImage(ctx, gateway.ImageRequest{Model: img.cfg.Model, Size: img.cfg.Size, Prompt: prompt})
}

// Tool exposes this generator to a text agent with its configured model and size.
func (img *Image) Tool() Tool { return img.tool }

// Stream delivers available previews followed by the final images.
func (img *Image) Stream(ctx context.Context, prompt string) iter.Seq2[ImageEvent, error] {
	return func(yield func(ImageEvent, error) bool) {
		req := gateway.ImageRequest{Model: img.cfg.Model, Size: img.cfg.Size, Prompt: prompt}
		for event, err := range gateway.StreamImage(ctx, req) {
			if err == nil && img.cfg.OnEvent != nil {
				img.cfg.OnEvent(ctx, event)
			}
			if !yield(event, err) {
				return
			}
		}
	}
}
