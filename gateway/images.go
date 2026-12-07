package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var ErrCapability = errors.New("unsupported model capability")

func (p *HTTPProvider) Image(ctx context.Context, r ImageRequest) ([]Image, error) {
	var path string
	var b obj
	switch p.Protocol {
	case Chat, Responses:
		path = "/v1/images/generations"
		b = obj{"model": r.Model, "prompt": r.Prompt, "n": 1}
		if r.Size != "" {
			b["size"] = r.Size
		}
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
