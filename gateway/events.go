package gateway

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

type parser struct {
	protocol       Protocol
	emit           func(Event) error
	parts          map[int]*Call
	usage          Usage
	hasUsage, done bool
	geminiCalls    int
	prelude        []any
	thinking       obj
}

func (s *parser) text(kind string, v any) error {
	t := str(v)
	if t == "" {
		return nil
	}
	return s.emit(Event{Type: kind, Text: t})
}
func (s *parser) call(id, name, args string) error {
	if name == "" {
		return errors.New("empty tool name")
	}
	call := Call{ID: id, Name: name, Arguments: args, prelude: s.prelude}
	s.prelude = nil
	return s.emit(Event{Type: "tool_call", Call: &call})
}
func (s *parser) meter(v any, input, output string) {
	m := object(v)
	if m == nil {
		return
	}
	s.hasUsage = true
	if n, ok := m[input]; ok {
		s.usage.Input = num(n)
	}
	if n, ok := m[output]; ok {
		s.usage.Output = num(n)
	}
}
func (s *parser) finish() error {
	indices := make([]int, 0, len(s.parts))
	for i := range s.parts {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	for _, i := range indices {
		c := s.parts[i]
		if err := s.call(c.ID, c.Name, c.Arguments); err != nil {
			return err
		}
	}
	if s.hasUsage {
		u := s.usage
		return s.emit(Event{Type: "usage", Usage: &u})
	}
	return nil
}
func (s *parser) fragment(i int) *Call {
	if s.parts[i] == nil {
		s.parts[i] = &Call{}
	}
	return s.parts[i]
}
func (s *parser) chat(v obj, delta bool) error {
	s.meter(v["usage"], "prompt_tokens", "completion_tokens")
	if s.protocol == Qwen {
		s.meter(v["usage"], "input_tokens", "output_tokens")
		v = object(v["output"])
	}
	choice := first(v["choices"])
	if choice == nil {
		if delta && s.hasUsage {
			return nil
		}
		return errors.New("missing upstream choice")
	}
	if reason := str(choice["finish_reason"]); reason != "" && reason != "null" {
		s.done = true
	}
	m := object(choice["message"])
	if delta && s.protocol == Chat {
		m = object(choice["delta"])
	}
	if err := s.text("reasoning", m["reasoning_content"]); err != nil {
		return err
	}
	if parts := list(m["content"]); s.protocol == Qwen && parts != nil {
		for _, part := range parts {
			if err := s.text("text", object(part)["text"]); err != nil {
				return err
			}
		}
	} else if err := s.text("text", m["content"]); err != nil {
		return err
	}
	for i, item := range list(m["tool_calls"]) {
		t := object(item)
		if idx, ok := t["index"]; ok {
			i = num(idx)
		}
		c := s.fragment(i)
		c.ID += str(t["id"])
		fn := object(t["function"])
		c.Name += str(fn["name"])
		c.Arguments += str(fn["arguments"])
	}
	return nil
}
func (s *parser) gemini(v obj) error {
	s.meter(v["usageMetadata"], "promptTokenCount", "candidatesTokenCount")
	if u := object(v["usageMetadata"]); u != nil {
		s.usage.Output += num(u["thoughtsTokenCount"])
	}
	c := first(v["candidates"])
	if c == nil {
		return errors.New("missing Gemini candidate")
	}
	if str(c["finishReason"]) != "" {
		s.done = true
	}
	for _, item := range list(object(c["content"])["parts"]) {
		p := object(item)
		kind := "text"
		if p["thought"] == true {
			kind = "reasoning"
		}
		if err := s.text(kind, p["text"]); err != nil {
			return err
		}
		if f := object(p["functionCall"]); f != nil {
			s.geminiCalls++
			id := str(f["id"])
			if id == "" {
				id = fmt.Sprintf("call-%d", s.geminiCalls)
			}
			if err := s.emit(Event{Type: "tool_call", Call: &Call{ID: id, Name: str(f["name"]), Arguments: jsonText(f["args"]), geminiPart: p}}); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *parser) full(v obj) error {
	if v["error"] != nil || str(v["code"]) != "" {
		return errors.New("upstream generation failed")
	}
	switch s.protocol {
	case Chat, Qwen:
		if err := s.chat(v, false); err != nil {
			return err
		}
	case Gemini:
		if err := s.gemini(v); err != nil {
			return err
		}
	case Claude:
		if v["content"] == nil {
			return errors.New("missing Anthropic content")
		}
		s.meter(v["usage"], "input_tokens", "output_tokens")
		for _, it := range list(v["content"]) {
			p := object(it)
			var err error
			switch p["type"] {
			case "text":
				err = s.text("text", p["text"])
			case "redacted_thinking":
				s.prelude = append(s.prelude, p)
			case "thinking":
				s.prelude = append(s.prelude, p)
				err = s.text("reasoning", p["thinking"])
			case "tool_use":
				err = s.call(str(p["id"]), str(p["name"]), jsonText(p["input"]))
			}
			if err != nil {
				return err
			}
		}
	case Responses:
		if v["output"] == nil {
			return errors.New("missing Responses output")
		}
		s.meter(v["usage"], "input_tokens", "output_tokens")
		for _, it := range list(v["output"]) {
			p := object(it)
			if p["type"] == "reasoning" {
				s.prelude = append(s.prelude, p)
			}
			if p["type"] == "function_call" {
				if err := s.call(str(p["call_id"]), str(p["name"]), str(p["arguments"])); err != nil {
					return err
				}
			}
			for _, a := range list(p["content"]) {
				if err := s.text("text", object(a)["text"]); err != nil {
					return err
				}
			}
			for _, a := range list(p["summary"]) {
				if err := s.text("reasoning", object(a)["text"]); err != nil {
					return err
				}
			}
		}
	}
	return s.finish()
}
func (s *parser) delta(v obj) error {
	t := str(v["type"])
	if t == "error" || v["error"] != nil || str(v["code"]) != "" {
		return errors.New("upstream stream failed")
	}
	switch s.protocol {
	case Chat, Qwen:
		return s.chat(v, true)
	case Gemini:
		return s.gemini(v)
	case Responses:
		switch t {
		case "response.output_text.delta":
			return s.text("text", v["delta"])
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			return s.text("reasoning", v["delta"])
		case "response.output_item.done":
			p := object(v["item"])
			if p["type"] == "reasoning" {
				s.prelude = append(s.prelude, p)
			}
			if p["type"] == "function_call" {
				return s.call(str(p["call_id"]), str(p["name"]), str(p["arguments"]))
			}
		case "response.completed":
			s.done = true
			s.meter(object(v["response"])["usage"], "input_tokens", "output_tokens")
		case "response.failed", "response.incomplete":
			return errors.New(t)
		}
	case Claude:
		i := num(v["index"])
		switch t {
		case "message_start":
			s.meter(object(v["message"])["usage"], "input_tokens", "output_tokens")
		case "content_block_start":
			p := object(v["content_block"])
			if p["type"] == "thinking" || p["type"] == "redacted_thinking" {
				s.thinking = p
			}
			if p["type"] == "tool_use" {
				s.parts[i] = &Call{ID: str(p["id"]), Name: str(p["name"])}
			}
		case "content_block_delta":
			p := object(v["delta"])
			switch p["type"] {
			case "input_json_delta":
				s.fragment(i).Arguments += str(p["partial_json"])
			case "text_delta":
				return s.text("text", p["text"])
			case "signature_delta":
				if s.thinking != nil {
					s.thinking["signature"] = str(s.thinking["signature"]) + str(p["signature"])
				}
			case "thinking_delta":
				if s.thinking != nil {
					s.thinking["thinking"] = str(s.thinking["thinking"]) + str(p["thinking"])
				}
				return s.text("reasoning", p["thinking"])
			}
		case "content_block_stop":
			if s.thinking != nil {
				s.prelude = append(s.prelude, s.thinking)
				s.thinking = nil
			}
			if c := s.parts[i]; c != nil {
				if strings.TrimSpace(c.Arguments) == "" {
					c.Arguments = "{}"
				}
				delete(s.parts, i)
				return s.call(c.ID, c.Name, c.Arguments)
			}
		case "message_delta":
			s.meter(v["usage"], "input_tokens", "output_tokens")
		case "message_stop":
			s.done = true
		}
	}
	return nil
}
