// Package agent orchestrates named agents using the gateway's per-step policies.
package agent

import (
	"context"
	"errors"
	"fmt"
	"github.com/xianhua347/slop-ai-gateway/gateway"
	"iter"
	"sync"
)

type Agent struct {
	Name, Model, Instructions string
	Tools                     []gateway.Tool
	MaxSteps                  int
}
type State struct {
	Version  uint64
	Messages []gateway.Message
}
type Session struct{ Tenant, ID string }
type Memory interface {
	Load(context.Context, Session) (State, error)
	Save(context.Context, Session, uint64, []gateway.Message) error
}

var ErrConflict = errors.New("session changed during run")

type LocalMemory struct {
	mu       sync.Mutex
	sessions map[Session]State
}

func (m *LocalMemory) Load(ctx context.Context, k Session) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[k]
	s.Messages = append([]gateway.Message(nil), s.Messages...)
	return s, ctx.Err()
}
func (m *LocalMemory) Save(ctx context.Context, k Session, version uint64, msgs []gateway.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.sessions[k].Version != version {
		return ErrConflict
	}
	if m.sessions == nil {
		m.sessions = map[Session]State{}
	}
	m.sessions[k] = State{version + 1, append([]gateway.Message(nil), msgs...)}
	return nil
}

type Event struct {
	Agent string `json:"agent"`
	gateway.Event
}
type Workflow struct {
	Agents       []Agent
	Memory       Memory
	HistoryLimit int
	OnEvent      func(context.Context, Event)
}

// Run passes each agent's response to the next. Commit memory only after the whole run succeeds.
func (w Workflow) Run(ctx context.Context, session, prompt string) iter.Seq2[Event, error] {
	return func(y func(Event, error) bool) {
		if len(w.Agents) == 0 || prompt == "" {
			y(Event{}, errors.New("agents and prompt required"))
			return
		}
		meta := gateway.MetadataFrom(ctx)
		key := Session{meta.TenantID, session}
		var state State
		if w.Memory != nil && session != "" {
			var err error
			state, err = w.Memory.Load(ctx, key)
			if err != nil {
				y(Event{}, err)
				return
			}
		}
		limit := w.HistoryLimit
		if limit <= 0 {
			limit = 32
		}
		trim := func(m []gateway.Message) []gateway.Message {
			if len(m) > limit {
				return m[len(m)-limit:]
			}
			return m
		}
		history := append(state.Messages, gateway.Message{Role: "user", Content: prompt})
		for i, a := range w.Agents {
			meta.AgentID = a.Name
			stepCtx := gateway.WithMetadata(ctx, meta)
			emit := func(e gateway.Event) bool {
				ev := Event{a.Name, e}
				if w.OnEvent != nil {
					w.OnEvent(stepCtx, ev)
				}
				return y(ev, nil)
			}
			if !emit(gateway.Event{Type: "agent_start"}) {
				return
			}
			msgs := append([]gateway.Message(nil), trim(history)...)
			if i > 0 {
				msgs = append(msgs, gateway.Message{Role: "user", Content: fmt.Sprintf("Continue the preceding work as %s.", a.Name)})
			}
			if a.Instructions != "" {
				msgs = append([]gateway.Message{{Role: "system", Content: a.Instructions}}, msgs...)
			}
			r := gateway.TextRequest{Model: a.Model, Messages: msgs, Tools: a.Tools, MaxSteps: a.MaxSteps}
			var reply string
			for e, err := range gateway.StreamText(stepCtx, r).Events() {
				if err != nil {
					if w.OnEvent != nil {
						w.OnEvent(stepCtx, Event{a.Name, gateway.Event{Type: "agent_error"}})
					}
					y(Event{Agent: a.Name}, err)
					return
				}
				if e.Type == "text" {
					reply += e.Text
				}
				if !emit(e) {
					return
				}
			}
			history = append(history, gateway.Message{Role: "assistant", Content: reply})
			if !emit(gateway.Event{Type: "agent_end"}) {
				return
			}
		}
		if session != "" && w.Memory != nil {
			if err := w.Memory.Save(ctx, key, state.Version, trim(history)); err != nil {
				y(Event{}, err)
				return
			}
		}
		y(Event{Event: gateway.Event{Type: "workflow_done"}}, nil)
	}
}
