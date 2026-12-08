package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
)

var ErrCapability = errors.New("unsupported model capability")

func (p *HTTPProvider) Image(ctx context.Context, r ImageRequest) ([]Image, error) {
	var path string
	var b obj
	switch p.Protocol {
	case Chat, Responses:
		path = "/v1/images/generations"
		b = openAIImageBody(r)
	case Gemini:
		id, err := idPath(r.Model)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(r.Model, "imagen-") {
			path = "/v1beta/models/" + id + ":predict"
			params := obj{"sampleCount": 1}
			if r.Size != "" {
				params["aspectRatio"] = r.Size
			}
			b = obj{"instances": []any{obj{"prompt": r.Prompt}}, "parameters": params}
		} else {
			path = "/v1beta/models/" + id + ":generateContent"
			cfg := obj{"responseModalities": []string{"TEXT", "IMAGE"}}
			if r.Size != "" {
				cfg["imageConfig"] = obj{"aspectRatio": r.Size}
			}
			b = obj{"contents": []any{obj{"parts": []any{obj{"text": r.Prompt}}}}, "generationConfig": cfg}
		}
	case Qwen:
		path = "/api/v1/services/aigc/multimodal-generation/generation"
		params := obj{"n": 1}
		if r.Size != "" {
			params["size"] = r.Size
		}
		b = obj{"model": r.Model, "input": obj{"messages": []any{obj{"role": "user", "content": []any{obj{"text": r.Prompt}}}}}, "parameters": params}
	default:
		return nil, fmt.Errorf("%w: %s image generation", ErrCapability, p.Protocol)
	}
	res, err := p.post(ctx, path, b, false)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var v obj
	if err = json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&v); err != nil {
		return nil, err
	}
	imgs := []Image{}
	add := func(url, data, mime string) {
		if url != "" || data != "" {
			imgs = append(imgs, Image{url, data, mime})
		}
	}
	switch p.Protocol {
	case Responses, Chat:
		for _, a := range list(v["data"]) {
			m := object(a)
			add(str(m["url"]), str(m["b64_json"]), "")
		}
	case Gemini:
		for _, a := range list(v["predictions"]) {
			m := object(a)
			add("", str(m["bytesBase64Encoded"]), str(m["mimeType"]))
		}
		for _, a := range list(object(first(v["candidates"])["content"])["parts"]) {
			m := object(object(a)["inlineData"])
			add("", str(m["data"]), str(m["mimeType"]))
		}
	case Qwen:
		for _, a := range list(object(first(object(v["output"])["choices"])["message"])["content"]) {
			add(str(object(a)["image"]), "", "")
		}
	}
	if len(imgs) == 0 {
		return nil, errors.New("no images in upstream response")
	}
	return imgs, nil
}

// ImageStreamProvider optionally delivers intermediate previews before returning final images.
type ImageStreamProvider interface {
	StreamImages(context.Context, ImageRequest, func(Image) error) ([]Image, error)
}

type ImageEvent struct {
	Type  string `json:"type"`
	Image Image  `json:"image"`
}

const (
	ImagePreview   = "image_preview"
	ImageCompleted = "image_completed"
)

// StreamImage yields any provider previews, then one event per billed final image.
func StreamImage(ctx context.Context, r ImageRequest) iter.Seq2[ImageEvent, error] {
	return func(yield func(ImageEvent, error) bool) {
		images, err := client(ctx).image(ctx, r, func(img Image) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !yield(ImageEvent{ImagePreview, img}, nil) {
				return errStop
			}
			return ctx.Err()
		})
		if errors.Is(err, errStop) {
			return
		}
		if err != nil {
			yield(ImageEvent{}, err)
			return
		}
		for _, img := range images {
			if err := ctx.Err(); err != nil {
				yield(ImageEvent{}, err)
				return
			}
			if !yield(ImageEvent{ImageCompleted, img}, nil) {
				return
			}
		}
	}
}

func (p *HTTPProvider) StreamImages(ctx context.Context, r ImageRequest, preview func(Image) error) ([]Image, error) {
	if (p.Protocol != Responses && p.Protocol != Chat) || !(strings.HasPrefix(r.Model, "gpt-image-") || r.Model == "chatgpt-image-latest") {
		return p.Image(ctx, r)
	}
	body := openAIImageBody(r)
	body["stream"] = true
	body["partial_images"] = 2
	res, err := p.post(ctx, "/v1/images/generations", body, true)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var final Image
	err = readSSE(res.Body, 64<<20, func(data string) error {
		if data == "[DONE]" {
			return nil
		}
		var e struct {
			Type   string          `json:"type"`
			Data   string          `json:"b64_json"`
			Format string          `json:"output_format"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return err
		}
		if e.Type == "error" || len(e.Error) > 0 && string(e.Error) != "null" {
			return errors.New("image generation failed upstream")
		}
		switch e.Type {
		case "image_generation.partial_image", "image_generation.completed":
			if e.Data == "" || final.Base64 != "" {
				return errors.New("invalid image stream event")
			}
			img := Image{Base64: e.Data}
			if e.Format != "" {
				img.MIME = "image/" + e.Format
			}
			if e.Type == "image_generation.partial_image" {
				return preview(img)
			}
			final = img
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if final.Base64 == "" {
		return nil, errors.New("incomplete image stream")
	}
	return []Image{final}, nil
}

func openAIImageBody(r ImageRequest) obj {
	body := obj{"model": r.Model, "prompt": r.Prompt, "n": 1}
	if r.Size != "" {
		body["size"] = r.Size
	}
	return body
}
