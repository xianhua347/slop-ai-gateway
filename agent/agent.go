// Package agent orchestrates named agents using the gateway's per-step policies.
package agent

import (
	"context"
	"errors"
	"sync"

	"github.com/xianhua347/slop-ai-gateway/gateway"
)

type Agent struct {
	Stream                    bool
	OnEvent                   func(context.Context, ModelEvent)
	Name, Model, Instructions string
	Tools                     []Tool
	MaxSteps                  int
}
type State struct {
	Version  uint64
	Messages []Message
}
type Session struct{ Tenant, ID string }
type Memory interface {
	Load(context.Context, Session) (State, error)
	Save(context.Context, Session, uint64, []Message) error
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
	s.Messages = append([]Message(nil), s.Messages...)
	return s, ctx.Err()
}
func (m *LocalMemory) Save(ctx context.Context, k Session, version uint64, msgs []Message) error {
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
	m.sessions[k] = State{version + 1, append([]Message(nil), msgs...)}
	return nil
}

type Event struct {
	Agent string `json:"agent"`
	gateway.Event
}
