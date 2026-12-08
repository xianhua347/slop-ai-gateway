package ai

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"

	"github.com/xianhua347/slop-ai-gateway/gateway"
)

// ChatConfig describes a conversation. HistoryLimit counts complete turns.
type ChatConfig struct {
	Stream              bool
	OnEvent             func(context.Context, Event)
	Model, Instructions string
	Memory              Memory
	HistoryLimit        int
}
type Chat struct{ cfg ChatConfig }

func NewChat(cfg ChatConfig) (*Chat, error) {
	if cfg.Model == "" || cfg.HistoryLimit < 0 {
		return nil, errors.New("chat requires a model and non-negative history limit")
	}
	if cfg.HistoryLimit == 0 {
		cfg.HistoryLimit = 16
	}
	if cfg.Memory == nil {
		cfg.Memory = &LocalMemory{}
	}
	return &Chat{cfg}, nil
}
func (c *Chat) load(ctx context.Context, session string) (Session, State, error) {
	key := Session{Tenant: MetadataFrom(ctx).TenantID, ID: session}
	if session == "" {
		return key, State{}, errors.New("chat session required")
	}
	st, err := c.cfg.Memory.Load(ctx, key)
	return key, st, err
}
func (c *Chat) History(ctx context.Context, session string) ([]Message, error) {
	_, st, err := c.load(ctx, session)
	return slices.Clone(st.Messages), err
}
func (c *Chat) Reset(ctx context.Context, session string) error {
	key, st, err := c.load(ctx, session)
	if err != nil {
		return err
	}
	return c.cfg.Memory.Save(ctx, key, st.Version, nil)
}

type turn struct {
	key     Session
	version uint64
	history []Message
	request gateway.TextRequest
}

func (c *Chat) prepare(ctx context.Context, session, prompt string, regenerate bool) (turn, error) {
	key, st, err := c.load(ctx, session)
	if err != nil {
		return turn{}, err
	}
	msgs := slices.Clone(st.Messages)
	if regenerate {
		n := len(msgs)
		if n < 2 || msgs[n-1].Role != "assistant" || msgs[n-2].Role != "user" {
			return turn{}, errors.New("chat has no completed turn to regenerate")
		}
		msgs = msgs[:n-1]
	} else {
		if strings.TrimSpace(prompt) == "" {
			return turn{}, errors.New("chat message required")
		}
		msgs = append(msgs, Message{Role: "user", Content: prompt})
	}
	// Keep the pending user message and at most HistoryLimit-1 older pairs.
	if len(msgs)/2 >= c.cfg.HistoryLimit {
		msgs = msgs[len(msgs)-1-2*(c.cfg.HistoryLimit-1):]
	}
	req := gateway.TextRequest{Stream: c.cfg.Stream, OnEvent: c.cfg.OnEvent, Model: c.cfg.Model, Messages: msgs, SkipCache: regenerate}
	if c.cfg.Instructions != "" {
		req.Messages = append([]Message{{Role: "system", Content: c.cfg.Instructions}}, msgs...)
	}
	return turn{key, st.Version, msgs, req}, nil
}
func (c *Chat) commit(ctx context.Context, t turn, answer string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.cfg.Memory.Save(ctx, t.key, t.version, append(t.history, Message{Role: "assistant", Content: answer}))
}
func (c *Chat) generate(ctx context.Context, session, prompt string, regen bool) (Result, error) {
	t, err := c.prepare(ctx, session, prompt, regen)
	if err != nil {
		return Result{}, err
	}
	r, err := gateway.GenerateText(ctx, t.request)
	if err != nil {
		return r, err
	}
	return r, c.commit(ctx, t, r.Text)
}
func (c *Chat) Send(ctx context.Context, session, prompt string) (Result, error) {
	return c.generate(ctx, session, prompt, false)
}
func (c *Chat) Regenerate(ctx context.Context, session string) (Result, error) {
	return c.generate(ctx, session, "", true)
}
func (c *Chat) Stream(ctx context.Context, session, prompt string) iter.Seq2[Event, error] {
	return c.stream(ctx, session, prompt, false)
}
func (c *Chat) StreamRegenerate(ctx context.Context, session string) iter.Seq2[Event, error] {
	return c.stream(ctx, session, "", true)
}
func (c *Chat) stream(ctx context.Context, session, prompt string, regen bool) iter.Seq2[Event, error] {
	return func(y func(Event, error) bool) {
		t, err := c.prepare(ctx, session, prompt, regen)
		if err != nil {
			y(Event{}, err)
			return
		}
		var answer strings.Builder
		for e, err := range gateway.StreamText(ctx, t.request).Events() {
			if err != nil {
				y(Event{}, err)
				return
			}
			if e.Type == "text" {
				answer.WriteString(e.Text)
			}
			if !y(e, nil) {
				return
			}
		}
		if err = c.commit(ctx, t, answer.String()); err != nil {
			y(Event{}, err)
		}
	}
}
